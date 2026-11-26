//go:build integration

package repositories_test

import (
	"encoding/json"
	"testing"
	"time"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func integrationDiscussionRepo(t *testing.T) *repositories.DiscussionRepository {
	t.Helper()
	resetRepositoryTestDB(t)

	repo, err := repositories.NewDiscussionRepository(repositoryTestDB, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	return repo
}

func seedDiscussionMatch(t *testing.T, jobID string) uuid.UUID {
	t.Helper()

	var companyID int
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &companyID, `
		INSERT INTO companies (ats, slug, name)
		VALUES ('custom', $1, 'Discussion Example')
		RETURNING id
	`, jobID))

	_, err := repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO jobs (id, ats_type, ats_id, url, title, company_id, description)
		VALUES ($1, 'custom', $1, 'https://example.com/job', 'Engineer', $2, 'Synthetic job')
	`, jobID, companyID)
	require.NoError(t, err)

	matchID := uuid.New()
	_, err = repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO matches (id, job_id, suitability_tier, version, model)
		VALUES ($1, $2, 'SUITABLE', 'v0.0.0', 'discussion-test')
	`, matchID, jobID)
	require.NoError(t, err)

	return matchID
}

func requireDiscussionPostgresError(t *testing.T, err error, code string) {
	t.Helper()

	var postgresError *pq.Error
	require.ErrorAs(t, err, &postgresError)
	assert.Equal(t, code, postgresError.SQLState())
}

func TestDiscussionHistoryOrderingAndIsolationIntegration(t *testing.T) {
	repo := integrationDiscussionRepo(t)
	matchID := seedDiscussionMatch(t, "discussion-main")
	otherMatchID := seedDiscussionMatch(t, "discussion-other")
	message := discussionTestMessage()
	message.MatchID = matchID
	message.Metadata = map[string]any{
		"nested": map[string]any{"count": json.Number("9007199254740993")},
		"items":  []any{json.Number("1.25"), true, nil},
	}

	first, second, third := message, message, message
	first.ID = uuid.MustParse("019a1234-0000-7000-8000-000000000003")
	first.CreatedAt = message.CreatedAt.Add(-time.Second)
	second.ID = uuid.MustParse("019a1234-0000-7000-8000-000000000001")
	second.Role = models.DiscussionRoleAssistant
	third.ID = uuid.MustParse("019a1234-0000-7000-8000-000000000002")
	third.Metadata = nil

	// Reverse insertion order ensures history uses timestamps and UUID tie-breaking.
	for _, input := range []models.DiscussionMessage{third, second, first} {
		require.NoError(t, repo.Save(t.Context(), input))
	}

	for _, scope := range []struct {
		matchID uuid.UUID
		userID  int
		chatID  int
	}{
		{matchID: otherMatchID, userID: message.UserID, chatID: message.ChatID},
		{matchID: matchID, userID: message.UserID + 1, chatID: message.ChatID},
		{matchID: matchID, userID: message.UserID, chatID: message.ChatID + 1},
	} {
		isolated := message
		isolated.ID = uuid.New()
		isolated.MatchID, isolated.UserID, isolated.ChatID = scope.matchID, scope.userID, scope.chatID
		require.NoError(t, repo.Save(t.Context(), isolated))

		history, err := repo.History(t.Context(), scope.matchID, scope.userID, scope.chatID)
		require.NoError(t, err)
		require.Len(t, history, 1)
		assert.Equal(t, isolated.ID, history[0].ID)
	}

	// Discussion history deliberately has no job soft-deletion or match-version filter.
	_, err := repositoryTestDB.ExecContext(t.Context(),
		`UPDATE jobs SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, "discussion-main")
	require.NoError(t, err)

	history, err := repo.History(t.Context(), matchID, message.UserID, message.ChatID)
	require.NoError(t, err)
	require.Len(t, history, 3)

	third.Metadata = map[string]any{}

	for i, expected := range []models.DiscussionMessage{first, second, third} {
		assert.True(t, history[i].CreatedAt.Equal(expected.CreatedAt))
		history[i].CreatedAt = history[i].CreatedAt.UTC()
		assert.Equal(t, expected, history[i])
	}

	empty, err := repo.History(t.Context(), uuid.New(), message.UserID, message.ChatID)
	require.NoError(t, err)
	assert.Equal(t, []models.DiscussionMessage{}, empty)
}

func TestDiscussionConstraintsIntegration(t *testing.T) {
	repo := integrationDiscussionRepo(t)
	message := discussionTestMessage()
	message.MatchID = seedDiscussionMatch(t, "discussion-constraints")
	message.Metadata = map[string]any{"kind": "context"}
	require.NoError(t, repo.Save(t.Context(), message))

	requireDiscussionPostgresError(t, repo.Save(t.Context(), message), "23505")

	duplicateContext := message
	duplicateContext.ID = uuid.New()
	err := repo.Save(t.Context(), duplicateContext)
	requireDiscussionPostgresError(t, err, "23505")

	var postgresError *pq.Error
	require.ErrorAs(t, err, &postgresError)
	assert.Equal(t, "discussion_messages_one_start", postgresError.Constraint)

	for _, scope := range []struct {
		matchID uuid.UUID
		userID  int
		chatID  int
	}{
		{matchID: seedDiscussionMatch(t, "discussion-context-other"), userID: message.UserID, chatID: message.ChatID},
		{matchID: message.MatchID, userID: message.UserID + 1, chatID: message.ChatID},
		{matchID: message.MatchID, userID: message.UserID, chatID: message.ChatID + 1},
	} {
		isolated := message
		isolated.ID = uuid.New()
		isolated.MatchID, isolated.UserID, isolated.ChatID = scope.matchID, scope.userID, scope.chatID
		require.NoError(t, repo.Save(t.Context(), isolated))
	}

	invalidRole := message
	invalidRole.ID, invalidRole.Role, invalidRole.Metadata = uuid.New(), "system", nil
	requireDiscussionPostgresError(t, repo.Save(t.Context(), invalidRole), "23514")

	missingMatch := message
	missingMatch.ID, missingMatch.MatchID = uuid.New(), uuid.New()
	requireDiscussionPostgresError(t, repo.Save(t.Context(), missingMatch), "23503")

	// The repository does not enforce service-level lifecycle or turn rules.
	for _, metadata := range []map[string]any{
		{"kind": "action", "action": "finish"},
		{"after_finish": true},
	} {
		next := message
		next.ID, next.Metadata = uuid.New(), metadata
		require.NoError(t, repo.Save(t.Context(), next))
	}

	history, err := repo.History(t.Context(), message.MatchID, message.UserID, message.ChatID)
	require.NoError(t, err)
	assert.Len(t, history, 3)
}

func TestDiscussionHistoryRejectsStoredNonObjectIntegration(t *testing.T) {
	repo := integrationDiscussionRepo(t)
	message := discussionTestMessage()
	message.MatchID = seedDiscussionMatch(t, "discussion-metadata")
	require.NoError(t, repo.Save(t.Context(), message))

	for _, metadata := range []string{"null", "[]", `"text"`, "7", "true"} {
		t.Run(metadata, func(t *testing.T) {
			_, err := repositoryTestDB.ExecContext(t.Context(),
				`UPDATE discussion_messages SET metadata = $1::jsonb WHERE id = $2`, metadata, message.ID)
			require.NoError(t, err)

			history, err := repo.History(t.Context(), message.MatchID, message.UserID, message.ChatID)
			require.Error(t, err)
			assert.Nil(t, history)
		})
	}
}

func TestDiscussionCascadeDeletionIntegration(t *testing.T) {
	for _, parent := range []string{"match", "job"} {
		t.Run(parent, func(t *testing.T) {
			repo := integrationDiscussionRepo(t)
			message := discussionTestMessage()
			message.MatchID = seedDiscussionMatch(t, "discussion-cascade")
			require.NoError(t, repo.Save(t.Context(), message))

			var err error
			if parent == "match" {
				_, err = repositoryTestDB.ExecContext(t.Context(), `DELETE FROM matches WHERE id = $1`, message.MatchID)
			} else {
				_, err = repositoryTestDB.ExecContext(t.Context(), `DELETE FROM jobs WHERE id = $1`, "discussion-cascade")
			}

			require.NoError(t, err)

			history, err := repo.History(t.Context(), message.MatchID, message.UserID, message.ChatID)
			require.NoError(t, err)
			assert.Equal(t, []models.DiscussionMessage{}, history)
		})
	}
}
