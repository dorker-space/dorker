package repositories_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func applicationTestPtr[T any](value T) *T { return &value }

func applicationTestMock(t *testing.T) (*sqlx.DB, sqlmock.Sqlmock) {
	t.Helper()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, mock.ExpectationsWereMet())
		mock.ExpectClose()
		assert.NoError(t, db.Close())
	})

	return sqlx.NewDb(db, "postgres"), mock
}

func applicationTestRepo(t *testing.T) (*repositories.ApplicationPacketRepository, sqlmock.Sqlmock) {
	t.Helper()

	db, mock := applicationTestMock(t)
	repo, err := repositories.NewApplicationPacketRepository(db, &repositories.Config{
		Applications: repositories.ApplicationsConfig{CurrentVersion: "v2.3.4", Iteration: 8},
	}, repositoryLogger(t))
	require.NoError(t, err)

	return repo, mock
}

func applicationTestRows(questions, materials any) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"application_id", "application_job_id", "application_match_id", "application_summary",
		"application_cover_letter", "application_questions", "application_materials_snapshot",
		"application_debug", "application_created_at", "application_updated_at",
	}).AddRow(
		5, "job-1", "00000000-0000-4000-8000-000000000001", "Summary",
		" Letter ", questions, materials, `{"classifier":"old"}`,
		time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC), nil,
	)
}

func TestApplicationPacketConstructorAndValidation(t *testing.T) {
	repo, err := repositories.NewApplicationPacketRepository(nil, &repositories.Config{}, repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrNilDB)
	assert.Nil(t, repo)

	db, _ := applicationTestMock(t)
	repo, err = repositories.NewApplicationPacketRepository(db, nil, repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrNilConfig)
	assert.Nil(t, repo)

	repo, err = repositories.NewApplicationPacketRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)
	_, err = repo.SavePacket(t.Context(), nil)
	require.ErrorIs(t, err, repositories.ErrNilApplicationPacket)
	_, err = repo.UpdatePacket(t.Context(), 1, models.ApplicationPacketUpdate{})
	require.ErrorIs(t, err, repositories.ErrNoApplicationPacketChanges)
	_, err = repo.UpdatePacket(t.Context(), 1, models.ApplicationPacketUpdate{
		Questions: models.Optional[[]models.Question]{Set: true},
	})
	require.ErrorIs(t, err, repositories.ErrNullApplicationQuestions)
}

func TestApplicationPacketLegacySnapshotMapping(t *testing.T) {
	repo, mock := applicationTestRepo(t)
	mock.ExpectQuery("SELECT .*a.id AS application_id").WithArgs(5).WillReturnRows(applicationTestRows(
		`["Plain question", "{\"question\":\"Encoded question\",\"answer\":null}", {"question":"Modern question","answer":" Exact "}, "null", "[1]"]`,
		`[{"path":"profile/cv/commercial","text":" Exact material "}, "{\"id\":\"profile/interview\",\"text\":\"Interview\"}", {"id":"preferred","path":"ignored"}, {}]`,
	))

	packet, err := repo.GetPacketByID(t.Context(), 5)
	require.NoError(t, err)
	require.NotNil(t, packet)
	assert.Equal(t, []models.Question{
		{Question: "Plain question"}, {Question: "Encoded question"},
		{Question: "Modern question", Answer: applicationTestPtr(" Exact ")},
		{Question: "null"}, {Question: "[1]"},
	}, packet.Questions)
	assert.Equal(t, []models.Material{
		{ID: "profile/cv/commercial", Text: " Exact material "},
		{ID: "profile/interview", Text: "Interview"}, {ID: "preferred"}, {},
	}, packet.Materials)
	assert.Equal(t, applicationTestPtr("Summary"), packet.Summary)
	assert.Equal(t, applicationTestPtr(`{"classifier":"old"}`), packet.Debug)
	assert.NotNil(t, packet.CreatedAt)
	assert.Nil(t, packet.UpdatedAt)
}

func TestApplicationPacketEmptyStorageAndMissingLookup(t *testing.T) {
	repo, mock := applicationTestRepo(t)
	for _, value := range []any{nil, "[]"} {
		mock.ExpectQuery("SELECT .*a.id AS application_id").WithArgs(5).
			WillReturnRows(applicationTestRows(value, value))

		packet, err := repo.GetPacketByID(t.Context(), 5)
		require.NoError(t, err)
		assert.Equal(t, []models.Question{}, packet.Questions)
		assert.Equal(t, []models.Material{}, packet.Materials)
	}

	mock.ExpectQuery("SELECT .*a.id AS application_id").WithArgs(404).WillReturnError(sql.ErrNoRows)

	packet, err := repo.GetPacketByID(t.Context(), 404)
	require.NoError(t, err)
	assert.Nil(t, packet)
}

func TestApplicationPacketRejectsMalformedStoredContent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		questions string
		materials string
	}{
		{"questions JSON", "invalid", "[]"},
		{"questions JSON null", "null", "[]"},
		{"questions JSON null whitespace", " \nnull\t ", "[]"},
		{"question object", `[{}]`, "[]"},
		{"question null", `[null]`, "[]"},
		{"question answer", `[{"question":"Q","answer":7}]`, "[]"},
		{"materials JSON", "[]", "invalid"},
		{"materials JSON null", "[]", "null"},
		{"materials JSON null whitespace", "[]", " \nnull\t "},
		{"material null", "[]", `[null]`},
		{"material string", "[]", `["not JSON"]`},
		{"material null ID", "[]", `[{"id":null}]`},
		{"material null text", "[]", `[{"text":null}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock := applicationTestRepo(t)
			mock.ExpectQuery("SELECT .*a.id AS application_id").WithArgs(5).
				WillReturnRows(applicationTestRows(tc.questions, tc.materials))

			packet, err := repo.GetPacketByID(t.Context(), 5)
			require.Error(t, err)
			assert.Nil(t, packet)
		})
	}
}

func TestApplicationPacketSaveBindsSnapshotsAndMutatesIdentityOnly(t *testing.T) {
	repo, mock := applicationTestRepo(t)
	matchID := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	packet := models.ApplicationPacket{
		ID: 99, JobID: "job-1", MatchID: matchID,
		Summary: applicationTestPtr(" Original summary "), CoverLetter: applicationTestPtr(" Completed "),
		Materials: []models.Material{{ID: "profile/cv/commercial", Text: "Material"}},
		Questions: []models.Question{{Question: "Question", Answer: applicationTestPtr("Answer")}},
		Debug:     applicationTestPtr(`{"raw":true}`), UpdatedAt: applicationTestPtr(time.Now()),
	}
	mock.ExpectQuery("INSERT INTO applications").WithArgs(
		"job-1", matchID.String(), `[{"id":"profile/cv/commercial","text":"Material"}]`,
		" Original summary ", " Completed ", `[{"question":"Question","answer":"Answer"}]`,
		`{"raw":true}`, "v2.3.4", 8, matchID.String(), "job-1",
	).WillReturnRows(applicationTestRows("[]", `[{"id":"saved","text":"Persisted"}]`))

	saved, err := repo.SavePacket(t.Context(), &packet)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, 5, packet.ID)
	assert.Equal(t, saved.CreatedAt, packet.CreatedAt)
	assert.Nil(t, packet.UpdatedAt)
	assert.Equal(t, []models.Material{{ID: "saved", Text: "Persisted"}}, saved.Materials)
	assert.Equal(t, []models.Material{{ID: "profile/cv/commercial", Text: "Material"}}, packet.Materials)
	assert.Equal(t, applicationTestPtr(" Completed "), packet.CoverLetter)
}

func TestApplicationPacketSaveDefaultsAndFailureMutationTiming(t *testing.T) {
	for _, stage := range []string{"missing parent", "database", "mapping"} {
		t.Run(stage, func(t *testing.T) {
			repo, mock := applicationTestRepo(t)
			packet := models.ApplicationPacket{ID: 99, JobID: "job", MatchID: uuid.New()}
			expectation := mock.ExpectQuery("INSERT INTO applications").WithArgs(
				"job", packet.MatchID.String(), "[]", nil, nil, "[]", nil,
				"v2.3.4", 8, packet.MatchID.String(), "job",
			)
			failure := errors.New("database failed")

			switch stage {
			case "missing parent":
				expectation.WillReturnError(sql.ErrNoRows)
			case "database":
				expectation.WillReturnError(failure)
			case "mapping":
				expectation.WillReturnRows(applicationTestRows("[null]", "[]"))
			}

			saved, err := repo.SavePacket(t.Context(), &packet)
			require.Error(t, err)
			assert.Nil(t, saved)
			assert.Equal(t, 99, packet.ID)
			assert.Nil(t, packet.CreatedAt)
			assert.Nil(t, packet.UpdatedAt)

			if stage == "missing parent" {
				require.ErrorIs(t, err, repositories.ErrMatchNotFound)
			}

			if stage == "database" {
				require.ErrorIs(t, err, failure)
			}
		})
	}
}

func TestApplicationPacketUpdatePresenceBindings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		update models.ApplicationPacketUpdate
		args   []driver.Value
	}{
		{"clear letter", models.ApplicationPacketUpdate{
			CoverLetter: models.Optional[*string]{Set: true},
		}, []driver.Value{true, nil, false, nil, false, nil, 5}},
		{"empty letter", models.ApplicationPacketUpdate{
			CoverLetter: models.Optional[*string]{Set: true, Value: applicationTestPtr("")},
		}, []driver.Value{true, "", false, nil, false, nil, 5}},
		{"clear questions", models.ApplicationPacketUpdate{
			Questions: models.Optional[[]models.Question]{Set: true, Value: []models.Question{}},
		}, []driver.Value{false, nil, true, "[]", false, nil, 5}},
		{"replace questions", models.ApplicationPacketUpdate{
			Questions: models.Optional[[]models.Question]{Set: true, Value: []models.Question{{Question: "Q"}}},
		}, []driver.Value{false, nil, true, `[{"question":"Q","answer":null}]`, false, nil, 5}},
		{"debug null", models.ApplicationPacketUpdate{
			Debug: models.Optional[*string]{Set: true},
		}, []driver.Value{false, nil, false, nil, true, nil, 5}},
		{"debug merge", models.ApplicationPacketUpdate{
			Debug: models.Optional[*string]{Set: true, Value: applicationTestPtr(`{"generation":1}`)},
		}, []driver.Value{false, nil, false, nil, true, `{"generation":1}`, 5}},
		{"ignore unset values", models.ApplicationPacketUpdate{
			CoverLetter: models.Optional[*string]{Value: applicationTestPtr("ignored")},
			Questions:   models.Optional[[]models.Question]{Set: true, Value: []models.Question{}},
			Debug:       models.Optional[*string]{Value: applicationTestPtr("invalid JSON, ignored")},
		}, []driver.Value{false, nil, true, "[]", false, nil, 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock := applicationTestRepo(t)
			mock.ExpectQuery("UPDATE applications AS a SET").WithArgs(tc.args...).
				WillReturnRows(applicationTestRows("[]", "[]"))

			packet, err := repo.UpdatePacket(t.Context(), 5, tc.update)
			require.NoError(t, err)
			assert.Equal(t, 5, packet.ID)
		})
	}
}

func TestApplicationPacketUpdateMissingAndDatabaseErrors(t *testing.T) {
	repo, mock := applicationTestRepo(t)
	update := models.ApplicationPacketUpdate{CoverLetter: models.Optional[*string]{Set: true}}

	mock.ExpectQuery("UPDATE applications").WillReturnError(sql.ErrNoRows)

	_, err := repo.UpdatePacket(t.Context(), 404, update)
	require.ErrorIs(t, err, repositories.ErrApplicationPacketNotFound)

	failure := errors.New("write failed")
	mock.ExpectQuery("UPDATE applications").WillReturnError(failure)

	_, err = repo.UpdatePacket(t.Context(), 5, update)
	require.ErrorIs(t, err, failure)
}

func TestApplicationPacketListSnapshotAndEmptyPage(t *testing.T) {
	repo, mock := applicationTestRepo(t)
	matchID := uuid.New()

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT EXISTS").WithArgs(matchID.String()).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT count\(\*\) FROM applications`).WithArgs(matchID.String()).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))
	mock.ExpectQuery("SELECT .*ORDER BY a.created_at DESC, a.id DESC LIMIT").WithArgs(matchID.String(), 1, 100).
		WillReturnRows(sqlmock.NewRows([]string{"application_id"}))
	mock.ExpectCommit()

	packets, total, err := repo.ListPackets(t.Context(), matchID, 1, 100)
	require.NoError(t, err)
	assert.Equal(t, 7, total)
	assert.Equal(t, []models.ApplicationPacket{}, packets)
}

func TestApplicationPacketListFailureRollbacks(t *testing.T) {
	for _, stage := range []string{"begin", "parent", "missing parent", "count", "page", "commit"} {
		t.Run(stage, func(t *testing.T) {
			repo, mock := applicationTestRepo(t)

			failure := errors.New("listing failed")
			if stage == "begin" {
				mock.ExpectBegin().WillReturnError(failure)
			} else {
				mock.ExpectBegin()
				applicationTestListFailureExpectations(mock, stage, failure)
			}

			packets, total, err := repo.ListPackets(t.Context(), uuid.New(), 1, 0)
			if stage == "missing parent" {
				require.ErrorIs(t, err, repositories.ErrMatchNotFound)
			} else {
				require.ErrorIs(t, err, failure)
			}

			assert.Nil(t, packets)
			assert.Zero(t, total)
		})
	}
}

func applicationTestListFailureExpectations(mock sqlmock.Sqlmock, stage string, failure error) {
	switch stage {
	case "parent":
		mock.ExpectQuery("SELECT EXISTS").WillReturnError(failure)
	case "missing parent":
		mock.ExpectQuery("SELECT EXISTS").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	default:
		mock.ExpectQuery("SELECT EXISTS").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

		if stage == "count" {
			mock.ExpectQuery(`SELECT count\(\*\)`).WillReturnError(failure)
		} else {
			mock.ExpectQuery(`SELECT count\(\*\)`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

			if stage == "page" {
				mock.ExpectQuery("SELECT .*a.id AS application_id").WillReturnError(failure)
			} else {
				mock.ExpectQuery("SELECT .*a.id AS application_id").
					WillReturnRows(sqlmock.NewRows([]string{"application_id"}))
				mock.ExpectCommit().WillReturnError(failure)

				return
			}
		}
	}

	mock.ExpectRollback()
}

func TestApplicationPacketCanceledContext(t *testing.T) {
	repo, _ := applicationTestRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := repo.GetPacketByID(ctx, 5)
	require.ErrorIs(t, err, context.Canceled)
}

func TestApplicationPacketPendingHydratesSharedMatchAndJob(t *testing.T) {
	repo, mock := applicationTestRepo(t)
	createdAt := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	matchID := uuid.New()
	mock.ExpectQuery("SELECT .*FROM applications AS a JOIN jobs").WithArgs(10).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "title", "description", "questions", "company_id", "company_name",
			"match_id", "match_job_id", "match_suitability_tier", "match_pipeline_status",
			"match_technical_capability_score", "match_strategic_value_score", "match_job_summary",
			"match_created_at", "match_updated_at", "match_debug",
			"application_id", "application_job_id", "application_match_id", "application_summary",
			"application_questions", "application_materials_snapshot", "application_created_at", "application_debug",
		}).AddRow(
			"job-1", "Engineer", "Description", `{"Job question"}`, 7, "Synthetic Company",
			matchID.String(), "job-1", "SUITABLE", "PENDING", 0.7, 0.8, "Historical summary",
			createdAt, nil, `{"match":true}`,
			9, "job-1", matchID.String(), "Application summary", `["Legacy question"]`,
			`[{"path":"profile/cv/commercial","text":"Candidate material"}]`, createdAt, `{"application":true}`,
		))

	jobs, err := repo.GetPendingPackets(t.Context(), 10)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	job := jobs[0]
	assert.Equal(t, "job-1", job.ID)
	assert.Equal(t, &models.Company{ID: 7, Name: "Synthetic Company"}, job.Company)
	assert.Equal(t, []string{"Job question"}, job.Questions)
	require.NotNil(t, job.Match)
	assert.Equal(t, matchID, job.Match.ID)
	assert.Equal(t, &models.JobAnalytics{Summary: "Historical summary"}, job.Match.JobSummary)
	assert.Equal(t, job.Match.CreatedAt, job.Match.UpdatedAt)
	assert.Equal(t, applicationTestPtr(`{"match":true}`), job.Match.Debug)
	require.NotNil(t, job.Application)
	assert.Equal(t, 9, job.Application.ID)
	assert.Equal(t, []models.Question{{Question: "Legacy question"}}, job.Application.Questions)
	assert.Equal(t, []models.Material{{ID: "profile/cv/commercial", Text: "Candidate material"}}, job.Application.Materials)
	assert.Equal(t, applicationTestPtr(`{"application":true}`), job.Application.Debug)
	assert.Equal(t, applicationTestPtr(createdAt), job.Application.CreatedAt)
}

func TestApplicationPacketPendingEmptyAndErrors(t *testing.T) {
	repo, mock := applicationTestRepo(t)
	mock.ExpectQuery("SELECT .*FROM applications AS a").WithArgs(1).
		WillReturnRows(sqlmock.NewRows([]string{"application_id"}))

	jobs, err := repo.GetPendingPackets(t.Context(), repositories.DefaultPendingApplicationPacketLimit)
	require.NoError(t, err)
	assert.Equal(t, []models.Job{}, jobs)

	failure := errors.New("pending failed")
	mock.ExpectQuery("SELECT .*FROM applications AS a").WillReturnError(failure)

	jobs, err = repo.GetPendingPackets(t.Context(), 1)
	require.ErrorIs(t, err, failure)
	assert.Nil(t, jobs)

	mock.ExpectQuery("SELECT .*FROM applications AS a").WillReturnRows(sqlmock.NewRows([]string{
		"application_questions", "match_job_summary",
	}).AddRow("[]", `{"summary":"S","pros":null}`))

	jobs, err = repo.GetPendingPackets(t.Context(), 1)
	require.ErrorContains(t, err, "map application job")
	assert.Nil(t, jobs)

	mock.ExpectQuery("SELECT .*FROM applications AS a").WillReturnRows(sqlmock.NewRows([]string{
		"application_questions",
	}).AddRow("[null]"))

	jobs, err = repo.GetPendingPackets(t.Context(), 1)
	require.ErrorContains(t, err, "decode application questions")
	assert.Nil(t, jobs)
}
