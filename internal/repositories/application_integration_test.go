//go:build integration

package repositories_test

import (
	"fmt"
	"testing"
	"time"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func applicationIntegrationRepo(t *testing.T) *repositories.ApplicationPacketRepository {
	t.Helper()
	resetRepositoryTestDB(t)

	repo, err := repositories.NewApplicationPacketRepository(repositoryTestDB, &repositories.Config{
		Applications: repositories.ApplicationsConfig{CurrentVersion: "v2.3.4", Iteration: 8},
	}, repositoryLogger(t))
	require.NoError(t, err)

	return repo
}

func applicationIntegrationParent(t *testing.T, jobID string) uuid.UUID {
	t.Helper()

	var companyID int

	err := repositoryTestDB.GetContext(t.Context(), &companyID, `
		INSERT INTO companies (ats, slug, name)
		VALUES ('custom', $1, 'Synthetic Company')
		RETURNING id
	`, jobID)
	require.NoError(t, err)
	_, err = repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO jobs (id, ats_type, ats_id, url, title, company_id, description, questions)
		VALUES ($1, 'custom', $1, 'https://example.com/job', 'Engineer', $2, 'Description', ARRAY['Job question'])
	`, jobID, companyID)
	require.NoError(t, err)

	matchID := uuid.New()
	_, err = repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO matches (
			id, job_id, suitability_tier, technical_capability_score, strategic_value_score,
			job_summary, debug, version, iteration
		)
		VALUES ($1, $2, 'SUITABLE', 0.7, 0.8, 'Legacy summary', '{"match":true}'::jsonb, 'v0.0.1', 1)
	`, matchID, jobID)
	require.NoError(t, err)

	return matchID
}

func applicationIntegrationPacket(matchID uuid.UUID) models.ApplicationPacket {
	return models.ApplicationPacket{
		JobID: "job-1", MatchID: matchID,
		Summary: applicationTestPtr(" Summary "), CoverLetter: applicationTestPtr(" Letter "),
		Questions: []models.Question{{Question: "Application question", Answer: applicationTestPtr(" Answer ")}},
		Materials: []models.Material{{ID: "profile/cv/commercial", Text: " Exact candidate material "}},
		Debug:     applicationTestPtr(`{"classifier":"old","shared":1}`),
	}
}

func TestApplicationPacketSnapshotRoundTripIntegration(t *testing.T) {
	repo := applicationIntegrationRepo(t)
	matchID := applicationIntegrationParent(t, "job-1")
	input := applicationIntegrationPacket(matchID)
	saved, err := repo.SavePacket(t.Context(), &input)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Positive(t, saved.ID)
	assert.Equal(t, saved.ID, input.ID)
	assert.Equal(t, saved.CreatedAt, input.CreatedAt)
	assert.Nil(t, saved.UpdatedAt)
	assert.Equal(t, input.Materials, saved.Materials)
	assert.Equal(t, input.Questions, saved.Questions)
	assert.Equal(t, input.Summary, saved.Summary)
	assert.Equal(t, input.CoverLetter, saved.CoverLetter)
	assert.JSONEq(t, *input.Debug, *saved.Debug)

	var stored struct {
		Version   string `db:"version"`
		Iteration int    `db:"iteration"`
		Snapshot  string `db:"materials_snapshot"`
	}

	err = repositoryTestDB.GetContext(t.Context(), &stored,
		`SELECT version, iteration, materials_snapshot FROM applications WHERE id = $1`, saved.ID)
	require.NoError(t, err)
	assert.Equal(t, "v2.3.4", stored.Version)
	assert.Equal(t, 8, stored.Iteration)
	assert.JSONEq(t, `[{"id":"profile/cv/commercial","text":" Exact candidate material "}]`, stored.Snapshot)

	_, err = repositoryTestDB.ExecContext(t.Context(), `
		UPDATE applications SET materials = ARRAY['00000000-0000-4000-8000-000000000001'::uuid]
		WHERE id = $1
	`, saved.ID)
	require.NoError(t, err)

	loaded, err := repo.GetPacketByID(t.Context(), saved.ID)
	require.NoError(t, err)
	assert.Equal(t, saved, loaded)

	pending, err := repo.GetPendingPackets(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, saved, pending[0].Application)
	assert.Equal(t, "Synthetic Company", pending[0].Company.Name)
	assert.Equal(t, []string{"Job question"}, pending[0].Questions)
	require.NotNil(t, pending[0].Match)
	assert.Equal(t, matchID, pending[0].Match.ID)
	assert.Equal(t, &models.JobAnalytics{Summary: "Legacy summary"}, pending[0].Match.JobSummary)
	assert.Equal(t, pending[0].Match.CreatedAt, pending[0].Match.UpdatedAt)
	assert.JSONEq(t, `{"match":true}`, *pending[0].Match.Debug)
}

func TestApplicationPacketPartialUpdatesIntegration(t *testing.T) {
	repo := applicationIntegrationRepo(t)
	matchID := applicationIntegrationParent(t, "job-1")
	input := applicationIntegrationPacket(matchID)
	saved, err := repo.SavePacket(t.Context(), &input)
	require.NoError(t, err)

	updated, err := repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		CoverLetter: models.Optional[*string]{Set: true},
	})
	require.NoError(t, err)
	assert.Nil(t, updated.CoverLetter)
	assert.Equal(t, saved.Questions, updated.Questions)
	assert.JSONEq(t, *saved.Debug, *updated.Debug)
	assert.NotNil(t, updated.UpdatedAt)
	assert.Equal(t, saved.Summary, updated.Summary)
	assert.Equal(t, saved.Materials, updated.Materials)

	updated, err = repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		CoverLetter: models.Optional[*string]{Set: true, Value: applicationTestPtr("")},
		Questions:   models.Optional[[]models.Question]{Set: true, Value: []models.Question{}},
		Debug:       models.Optional[*string]{Set: true, Value: applicationTestPtr(`{"generation":true,"shared":2}`)},
	})
	require.NoError(t, err)
	assert.Equal(t, applicationTestPtr(""), updated.CoverLetter)
	assert.Equal(t, []models.Question{}, updated.Questions)
	assert.JSONEq(t, `{"classifier":"old","generation":true,"shared":2}`, *updated.Debug)

	updated, err = repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		Debug: models.Optional[*string]{Set: true},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"classifier":"old","generation":true,"shared":2}`, *updated.Debug)

	replacement := []models.Question{{Question: "New question"}}
	updated, err = repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		Questions: models.Optional[[]models.Question]{Set: true, Value: replacement},
	})
	require.NoError(t, err)
	assert.Equal(t, replacement, updated.Questions)
	assert.Equal(t, applicationTestPtr(""), updated.CoverLetter)

	_, err = repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{})
	require.ErrorIs(t, err, repositories.ErrNoApplicationPacketChanges)
	_, err = repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		Questions: models.Optional[[]models.Question]{Set: true},
	})
	require.ErrorIs(t, err, repositories.ErrNullApplicationQuestions)

	pending, err := repo.GetPendingPackets(t.Context(), 1)
	require.NoError(t, err)
	assert.Empty(t, pending)
}

func TestApplicationPacketDebugJSONBConcatenationIntegration(t *testing.T) {
	repo := applicationIntegrationRepo(t)
	matchID := applicationIntegrationParent(t, "job-1")
	input := models.ApplicationPacket{JobID: "job-1", MatchID: matchID}
	saved, err := repo.SavePacket(t.Context(), &input)
	require.NoError(t, err)
	assert.Nil(t, saved.Debug)
	assert.Equal(t, []models.Question{}, saved.Questions)
	assert.Equal(t, []models.Material{}, saved.Materials)

	updated, err := repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		Debug: models.Optional[*string]{Set: true},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, *updated.Debug)

	updated, err = repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		Debug: models.Optional[*string]{Set: true, Value: applicationTestPtr(`[1,2]`)},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `[{},1,2]`, *updated.Debug)

	updated, err = repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		Debug: models.Optional[*string]{Set: true, Value: applicationTestPtr(`"text"`)},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `[{},1,2,"text"]`, *updated.Debug)

	_, err = repo.UpdatePacket(t.Context(), saved.ID, models.ApplicationPacketUpdate{
		Debug: models.Optional[*string]{Set: true, Value: applicationTestPtr("invalid JSON")},
	})
	require.Error(t, err)
}

func TestApplicationPacketLegacySnapshotIntegration(t *testing.T) {
	repo := applicationIntegrationRepo(t)
	matchID := applicationIntegrationParent(t, "job-1")

	var packetID int

	err := repositoryTestDB.GetContext(t.Context(), &packetID, `
		INSERT INTO applications (job_id, match_id, materials_snapshot, questions, debug)
		VALUES ('job-1', $1, $2::jsonb, $3::jsonb, '"raw JSON string"'::jsonb)
		RETURNING id
	`, matchID,
		`[{"path":"profile/cv/commercial","text":"Exact"}, "{\"id\":\"profile/interview\",\"text\":\"Interview\"}"]`,
		`["Legacy question", "{\"question\":\"Encoded question\",\"answer\":null}", {"question":"Modern","answer":"Answer"}]`)
	require.NoError(t, err)

	packet, err := repo.GetPacketByID(t.Context(), packetID)
	require.NoError(t, err)
	assert.Equal(t, []models.Material{
		{ID: "profile/cv/commercial", Text: "Exact"}, {ID: "profile/interview", Text: "Interview"},
	}, packet.Materials)
	assert.Equal(t, []models.Question{
		{Question: "Legacy question"}, {Question: "Encoded question"},
		{Question: "Modern", Answer: applicationTestPtr("Answer")},
	}, packet.Questions)
	assert.Equal(t, applicationTestPtr(`"raw JSON string"`), packet.Debug)
}

func TestApplicationPacketJSONNullStorageIntegration(t *testing.T) {
	for _, tc := range []struct {
		name          string
		questions     any
		materials     string
		errorContains string
	}{
		{name: "SQL NULL questions", questions: nil, materials: "[]"},
		{name: "empty arrays", questions: "[]", materials: "[]"},
		{name: "JSON null questions", questions: "null", materials: "[]", errorContains: "decode application questions"},
		{name: "JSON null snapshot", questions: "[]", materials: "null", errorContains: "decode application materials snapshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := applicationIntegrationRepo(t)
			matchID := applicationIntegrationParent(t, "job-1")

			var packetID int

			err := repositoryTestDB.GetContext(t.Context(), &packetID, `
				INSERT INTO applications (job_id, match_id, questions, materials_snapshot)
				VALUES ('job-1', $1, CAST($2 AS jsonb), CAST($3 AS jsonb))
				RETURNING id
			`, matchID, tc.questions, tc.materials)
			require.NoError(t, err)

			packet, err := repo.GetPacketByID(t.Context(), packetID)
			if tc.errorContains != "" {
				require.ErrorContains(t, err, tc.errorContains)
				assert.Nil(t, packet)
			} else {
				require.NoError(t, err)
				require.NotNil(t, packet)
				assert.Equal(t, []models.Question{}, packet.Questions)
				assert.Equal(t, []models.Material{}, packet.Materials)
			}

			packets, total, err := repo.ListPackets(t.Context(), matchID, 1, 0)
			if tc.errorContains != "" {
				require.ErrorContains(t, err, tc.errorContains)
				assert.Nil(t, packets)
				assert.Zero(t, total)
			} else {
				require.NoError(t, err)
				require.Len(t, packets, 1)
				assert.Equal(t, 1, total)
			}

			pending, err := repo.GetPendingPackets(t.Context(), 1)
			if tc.errorContains != "" {
				require.ErrorContains(t, err, tc.errorContains)
				assert.Nil(t, pending)
			} else {
				require.NoError(t, err)
				require.Len(t, pending, 1)
				assert.Equal(t, packet, pending[0].Application)
			}
		})
	}
}

func TestApplicationPacketPaginationIntegration(t *testing.T) {
	repo := applicationIntegrationRepo(t)
	matchID := applicationIntegrationParent(t, "job-1")
	otherMatchID := applicationIntegrationParent(t, "job-other")
	createdAt := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	ids := make([]int, 3)

	for i := range ids {
		err := repositoryTestDB.GetContext(t.Context(), &ids[i], `
			INSERT INTO applications (job_id, match_id, materials_snapshot, created_at)
			VALUES ('job-1', $1, '[]'::jsonb, $2) RETURNING id
		`, matchID, createdAt)
		require.NoError(t, err)
	}

	_, err := repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO applications (job_id, match_id, materials_snapshot, deleted_at)
		VALUES ('job-1', $1, '[]'::jsonb, CURRENT_TIMESTAMP);
	`, matchID)
	require.NoError(t, err)
	_, err = repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO applications (job_id, match_id, materials_snapshot)
		VALUES ('job-other', $1, '[]'::jsonb)
	`, otherMatchID)
	require.NoError(t, err)

	packets, total, err := repo.ListPackets(t.Context(), matchID, 1, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	require.Len(t, packets, 1)
	assert.Equal(t, ids[1], packets[0].ID)

	packets, total, err = repo.ListPackets(t.Context(), matchID, 10, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	require.Len(t, packets, 3)
	assert.Equal(t, ids[2], packets[0].ID)
	assert.Equal(t, ids[0], packets[2].ID)

	packets, total, err = repo.ListPackets(t.Context(), matchID, 2, 50)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Equal(t, []models.ApplicationPacket{}, packets)

	_, _, err = repo.ListPackets(t.Context(), uuid.New(), 10, 0)
	require.ErrorIs(t, err, repositories.ErrMatchNotFound)
}

func TestApplicationPacketMissingAndSoftDeletedParentsIntegration(t *testing.T) {
	repo := applicationIntegrationRepo(t)
	matchID := applicationIntegrationParent(t, "job-1")
	otherMatchID := applicationIntegrationParent(t, "job-other")

	for _, input := range []models.ApplicationPacket{
		{JobID: "job-1", MatchID: uuid.New()},
		{JobID: "missing", MatchID: matchID},
		{JobID: "job-1", MatchID: otherMatchID},
	} {
		input.ID = 99
		saved, err := repo.SavePacket(t.Context(), &input)
		require.ErrorIs(t, err, repositories.ErrMatchNotFound)
		assert.Nil(t, saved)
		assert.Equal(t, 99, input.ID)
		assert.Nil(t, input.CreatedAt)
	}

	input := applicationIntegrationPacket(matchID)
	saved, err := repo.SavePacket(t.Context(), &input)
	require.NoError(t, err)
	_, err = repositoryTestDB.ExecContext(t.Context(), `UPDATE jobs SET deleted_at = CURRENT_TIMESTAMP WHERE id = 'job-1'`)
	require.NoError(t, err)
	_, err = repo.SavePacket(t.Context(), &input)
	require.ErrorIs(t, err, repositories.ErrMatchNotFound)
	_, _, err = repo.ListPackets(t.Context(), matchID, 10, 0)
	require.ErrorIs(t, err, repositories.ErrMatchNotFound)
	applicationIntegrationAssertUnavailable(t, repo, saved.ID)
}

func applicationIntegrationAssertUnavailable(t *testing.T, repo *repositories.ApplicationPacketRepository, packetID int) {
	t.Helper()

	packet, err := repo.GetPacketByID(t.Context(), packetID)
	require.NoError(t, err)
	assert.Nil(t, packet)
	_, err = repo.UpdatePacket(t.Context(), packetID, models.ApplicationPacketUpdate{
		CoverLetter: models.Optional[*string]{Set: true},
	})
	require.ErrorIs(t, err, repositories.ErrApplicationPacketNotFound)
	pending, err := repo.GetPendingPackets(t.Context(), 10)
	require.NoError(t, err)
	assert.Empty(t, pending)
}

func TestApplicationPacketSoftDeletionAndPendingLimitsIntegration(t *testing.T) {
	repo := applicationIntegrationRepo(t)
	matchID := applicationIntegrationParent(t, "job-1")

	for i := range 3 {
		input := applicationIntegrationPacket(matchID)
		input.CoverLetter = applicationTestPtr(fmt.Sprintf("Letter %d", i))
		_, err := repo.SavePacket(t.Context(), &input)
		require.NoError(t, err)
	}

	pending, err := repo.GetPendingPackets(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	_, err = repositoryTestDB.ExecContext(t.Context(), `UPDATE applications SET deleted_at = CURRENT_TIMESTAMP`)
	require.NoError(t, err)
	applicationIntegrationAssertUnavailable(t, repo, pending[0].Application.ID)
	packets, total, err := repo.ListPackets(t.Context(), matchID, 10, 0)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, packets)
	packet, err := repo.GetPacketByID(t.Context(), 99999)
	require.NoError(t, err)
	assert.Nil(t, packet)
	_, err = repo.UpdatePacket(t.Context(), 99999, models.ApplicationPacketUpdate{
		Debug: models.Optional[*string]{Set: true},
	})
	require.ErrorIs(t, err, repositories.ErrApplicationPacketNotFound)
}
