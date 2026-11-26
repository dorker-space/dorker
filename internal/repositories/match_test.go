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
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var matchUnitID = uuid.MustParse("019a0000-0000-7000-8000-000000000001")

func newMatchMock(t *testing.T) (*sqlx.DB, sqlmock.Sqlmock) {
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

func matchUnitConfig() *repositories.Config {
	return &repositories.Config{Matches: repositories.MatchesConfig{
		Model: "synthetic", CurrentVersion: "0.3.1", MinAcceptedVersion: "0.3.0", Iteration: 2,
	}}
}

func matchUnitRepo(t *testing.T) (*repositories.MatchRepository, sqlmock.Sqlmock) {
	t.Helper()

	db, mock := newMatchMock(t)
	repo, err := repositories.NewMatchRepository(db, matchUnitConfig(), repositoryLogger(t))
	require.NoError(t, err)

	return repo, mock
}

func matchUnitRows(summary, debug, updated driver.Value) *sqlmock.Rows {
	created := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)

	return sqlmock.NewRows([]string{
		"id", "title", "company_id", "company_name", "description", "questions",
		"match_id", "match_job_id", "match_technical_capability_score", "match_strategic_value_score",
		"match_suitability_tier", "match_pipeline_status", "match_created_at", "match_updated_at",
		"match_job_summary", "match_rejection_reason", "match_debug",
	}).AddRow("job", "Engineer", 7, "Synthetic", nil, nil,
		matchUnitID.String(), "job", 0.8123456789, 0.923456789,
		"SUITABLE", "PENDING", created, updated, summary, nil, debug)
}

func TestNewMatchRepository(t *testing.T) {
	db, _ := newMatchMock(t)

	for _, tt := range []struct {
		name string
		db   *sqlx.DB
		cfg  *repositories.Config
		want error
	}{
		{name: "nil db", cfg: matchUnitConfig(), want: repositories.ErrNilDB},
		{name: "nil config", db: db, want: repositories.ErrNilConfig},
		{name: "both nil", want: repositories.ErrNilDB},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, err := repositories.NewMatchRepository(tt.db, tt.cfg, repositoryLogger(t))
			require.ErrorIs(t, err, tt.want)
			assert.Nil(t, repo)
		})
	}

	repo, err := repositories.NewMatchRepository(db, matchUnitConfig(), repositoryLogger(t))
	require.NoError(t, err)
	assert.NotNil(t, repo)
	assert.Equal(t, models.PipelineStatus("APPLIED"), models.Applied)
}

func TestMatchSummaryHydrationCompatibility(t *testing.T) {
	for _, tt := range []struct {
		name    string
		raw     driver.Value
		want    *models.JobAnalytics
		invalid bool
	}{
		{name: "null"},
		{name: "blank", raw: " \n\t"},
		{name: "structured", raw: `{"summary":"Scope","pros":"Growth","cons":"Risk"}`, want: &models.JobAnalytics{Summary: "Scope", Pros: "Growth", Cons: "Risk"}},
		{name: "default fields", raw: `{"summary":"Scope","ignored":42}`, want: &models.JobAnalytics{Summary: "Scope"}},
		{name: "plain legacy", raw: " Historical prose ", want: &models.JobAnalytics{Summary: " Historical prose "}},
		{name: "invalid JSON", raw: "{not valid JSON}", want: &models.JobAnalytics{Summary: "{not valid JSON}"}},
		{name: "array", raw: `["legacy text"]`, want: &models.JobAnalytics{Summary: `["legacy text"]`}},
		{name: "quoted", raw: `"quoted text"`, want: &models.JobAnalytics{Summary: `"quoted text"`}},
		{name: "null JSON", raw: `null`, want: &models.JobAnalytics{Summary: `null`}},
		{name: "missing summary", raw: `{"pros":"Growth"}`, want: &models.JobAnalytics{Summary: `{"pros":"Growth"}`}},
		{name: "numeric summary", raw: `{"summary":12}`, want: &models.JobAnalytics{Summary: `{"summary":12}`}},
		{name: "invalid pros", raw: `{"summary":"Scope","pros":[]}`, invalid: true},
		{name: "null cons", raw: `{"summary":"Scope","cons":null}`, invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, mock := matchUnitRepo(t)
			mock.ExpectQuery("SELECT .*j.id").WithArgs(matchUnitID).
				WillReturnRows(matchUnitRows(tt.raw, `{"raw":true}`, nil))

			job, err := repo.GetJobByMatchID(t.Context(), matchUnitID)
			if tt.invalid {
				require.Error(t, err)
				assert.Nil(t, job)

				return
			}

			require.NoError(t, err)
			require.NotNil(t, job)
			require.NotNil(t, job.Match)
			assert.Equal(t, tt.want, job.Match.JobSummary)
			assert.Equal(t, &models.Company{ID: 7, Name: "Synthetic"}, job.Company)
			assert.Empty(t, job.Description)
			assert.Equal(t, []string{}, job.Questions)
			assert.Equal(t, 0.8123456789, job.Match.TechnicalCapabilityScore)
			assert.Equal(t, job.Match.CreatedAt, job.Match.UpdatedAt)
			require.NotNil(t, job.Match.Debug)
			assert.JSONEq(t, `{"raw":true}`, *job.Match.Debug)
		})
	}
}

func TestSaveMatchReturnsPersistedDefaults(t *testing.T) {
	repo, mock := matchUnitRepo(t)
	inputTime := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	dbTime := time.Now().UTC().Truncate(time.Microsecond)
	debug := `{"raw":true}`
	input := models.MatchedJob{
		ID: matchUnitID, JobID: "job", TechnicalCapabilityScore: 0.8, StrategicValueScore: 0.9,
		SuitabilityTier: models.Suitable, PipelineStatus: models.Applied, CreatedAt: &inputTime,
		JobSummary: &models.JobAnalytics{Summary: "Scope", Pros: "Growth", Cons: "Risk"}, Debug: &debug,
	}
	mock.ExpectQuery("INSERT INTO matches").WithArgs(matchUnitID, "job", 0.8, 0.9, "SUITABLE",
		`{"summary":"Scope","pros":"Growth","cons":"Risk"}`, nil, debug, "synthetic", "0.3.1", 2).
		WillReturnRows(sqlmock.NewRows([]string{
			"match_id", "match_job_id", "match_technical_capability_score", "match_strategic_value_score",
			"match_suitability_tier", "match_pipeline_status", "match_created_at", "match_updated_at",
			"match_job_summary", "match_debug",
		}).AddRow(matchUnitID.String(), "job", 0.8, 0.9, "SUITABLE", "PENDING", dbTime, dbTime,
			`{"summary":"Scope","pros":"Growth","cons":"Risk"}`, debug))

	saved, err := repo.SaveMatch(t.Context(), input)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, input.ID, saved.ID)
	assert.Equal(t, models.Pending, saved.PipelineStatus)
	assert.Equal(t, &dbTime, saved.CreatedAt)
	assert.Equal(t, &dbTime, saved.UpdatedAt)
	assert.Equal(t, input.JobSummary, saved.JobSummary)
	assert.Equal(t, models.Applied, input.PipelineStatus)
	assert.Equal(t, &inputTime, input.CreatedAt)

	failure := &pq.Error{Code: "23505", Message: "duplicate"}
	mock.ExpectQuery("INSERT INTO matches").WillReturnError(failure)

	_, err = repo.SaveMatch(t.Context(), input)
	require.ErrorIs(t, err, failure)
}

func TestMatchMissingAndNullSemantics(t *testing.T) {
	repo, mock := matchUnitRepo(t)
	mock.ExpectQuery("SELECT .*j.id").WithArgs(matchUnitID).WillReturnError(sql.ErrNoRows)
	job, err := repo.GetJobByMatchID(t.Context(), matchUnitID)
	require.NoError(t, err)
	assert.Nil(t, job)

	mock.ExpectQuery("SELECT .*j.id").WithArgs("missing").WillReturnError(sql.ErrNoRows)

	job, err = repo.GetLatestMatchByJobID(t.Context(), "missing")
	require.NoError(t, err)
	assert.Nil(t, job)

	mock.ExpectQuery("SELECT .*j.id").WithArgs("0.3.0", "{}", 0).WillReturnError(sql.ErrNoRows)

	job, err = repo.GetMatchedJob(t.Context(), []models.SuitabilityTier{}, 0)
	require.NoError(t, err)
	assert.Nil(t, job)

	mock.ExpectQuery("SELECT m.debug").WithArgs(matchUnitID).
		WillReturnRows(sqlmock.NewRows([]string{"debug"}).AddRow(nil))
	debug, err := repo.GetMatchDebug(t.Context(), matchUnitID)
	require.NoError(t, err)
	assert.Nil(t, debug)

	mock.ExpectQuery("SELECT m.debug").WithArgs(matchUnitID).WillReturnError(sql.ErrNoRows)
	_, err = repo.GetMatchDebug(t.Context(), matchUnitID)
	require.ErrorIs(t, err, repositories.ErrMatchNotFound)

	mock.ExpectQuery("UPDATE matches AS m SET pipeline_status").WithArgs(matchUnitID, "APPLIED").WillReturnError(sql.ErrNoRows)
	require.ErrorIs(t, repo.UpdatePipelineStatus(t.Context(), matchUnitID, models.Applied), repositories.ErrMatchNotFound)

	require.ErrorIs(t, repo.ReportMatch(t.Context(), matchUnitID, " \n "), repositories.ErrEmptyReportMessage)
	mock.ExpectExec("UPDATE matches AS m SET reported").WithArgs("Report", matchUnitID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, repo.ReportMatch(t.Context(), matchUnitID, " Report "), repositories.ErrMatchNotFound)

	mock.ExpectExec("UPDATE matches SET job_summary").WithArgs(matchUnitID, `{"summary":"Scope","pros":"","cons":""}`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, repo.UpdateSummary(t.Context(), matchUnitID, models.JobAnalytics{Summary: "Scope"}))

	mock.ExpectExec("UPDATE jobs SET questions").WithArgs(matchUnitID, " Question ").WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, repo.AppendQuestion(t.Context(), matchUnitID, " Question "))
}

func TestMatchVersionFallbackAndLimits(t *testing.T) {
	db, mock := newMatchMock(t)
	cfg := matchUnitConfig()
	cfg.Matches.MinAcceptedVersion = ""
	repo, err := repositories.NewMatchRepository(db, cfg, repositoryLogger(t))
	require.NoError(t, err)

	mock.ExpectQuery("SELECT m.id FROM matches").WithArgs("0.3.1", 12).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(matchUnitID.String()))

	ids, err := repo.GetPendingSummaryMatchIDs(t.Context(), 12)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{matchUnitID}, ids)

	mock.ExpectQuery("SELECT .*j.id").WithArgs("0.3.1", "604800.000000000 seconds", 8).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title"}).AddRow("candidate", "Engineer"))

	jobs, err := repo.GetMatchedJobs(t.Context(), 7*24*time.Hour, 8)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, "candidate", jobs[0].ID)

	// Only the retained match subconfig is observed, including later updates.
	cfg.Matches.MinAcceptedVersion = "0.2.0"

	mock.ExpectQuery("WITH ranked").WithArgs("0.2.0", "{}").
		WillReturnRows(sqlmock.NewRows([]string{"suitability_tier", "total"}))

	counts, err := repo.GetMatchesStats(t.Context(), []string{})
	require.NoError(t, err)
	assert.Equal(t, models.MatchCounts{}, counts)
}

func matchExpectListing(mock sqlmock.Sqlmock, stage string, failure error) {
	begin := mock.ExpectBegin()
	if stage == "begin" {
		begin.WillReturnError(failure)

		return
	}

	count := mock.ExpectQuery("WITH ranked.*SELECT count").WithArgs("0.3.0", nil, "{}")
	if stage == "count" {
		count.WillReturnError(failure)
		mock.ExpectRollback()

		return
	}

	count.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(9))

	page := mock.ExpectQuery("WITH ranked.*c.name AS company_name").WithArgs("0.3.0", nil, "{}", 3, 20)
	if stage == "page" {
		page.WillReturnError(failure)
		mock.ExpectRollback()

		return
	}

	page.WillReturnRows(sqlmock.NewRows([]string{"id"}))

	commit := mock.ExpectCommit()
	if stage == "commit" {
		commit.WillReturnError(failure)
	}
}

func TestMatchListingsTransactionsAndFilters(t *testing.T) {
	for _, applications := range []bool{false, true} {
		name := "matches"
		if applications {
			name = "application matches"
		}

		t.Run(name, func(t *testing.T) {
			for _, stage := range []string{"success", "begin", "count", "page", "commit"} {
				t.Run(stage, func(t *testing.T) {
					repo, mock := matchUnitRepo(t)
					failure := errors.New("snapshot failure")
					matchExpectListing(mock, stage, failure)

					list := repo.GetMatches
					if applications {
						list = repo.GetApplicationMatches
					}

					jobs, total, err := list(t.Context(), nil, []string{}, 3, 20)
					if stage != "success" {
						require.ErrorIs(t, err, failure)
						assert.Nil(t, jobs)
						assert.Zero(t, total)

						return
					}

					require.NoError(t, err)
					assert.Equal(t, []models.Job{}, jobs)
					assert.Equal(t, 9, total)
				})
			}
		})
	}
}

func TestMatchIOPropagatesContextAndDatabaseErrors(t *testing.T) {
	repo, mock := matchUnitRepo(t)
	failure := errors.New("database failure")
	mock.ExpectQuery("SELECT m.debug").WillReturnError(failure)

	_, err := repo.GetMatchDebug(t.Context(), matchUnitID)
	require.ErrorIs(t, err, failure)

	mock.ExpectExec("UPDATE jobs").WillReturnError(failure)
	require.ErrorIs(t, repo.AppendQuestion(t.Context(), matchUnitID, "Question"), failure)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = repo.GetMatchedJobs(ctx, time.Hour, 1)
	require.ErrorIs(t, err, context.Canceled)
}
