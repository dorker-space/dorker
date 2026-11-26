package repositories_test

import (
	"context"
	"encoding/json"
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

func newDiscussionMock(t *testing.T) (*sqlx.DB, sqlmock.Sqlmock) {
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

func discussionTestMessage() models.DiscussionMessage {
	return models.DiscussionMessage{
		ID:      uuid.MustParse("019a1234-0000-7000-8000-000000000001"),
		MatchID: uuid.MustParse("019a1234-0000-7000-8000-000000000002"),
		UserID:  42, ChatID: -1234567890123,
		Role: models.DiscussionRoleUser, Content: "Synthetic discussion",
		CreatedAt: time.Date(2026, time.November, 25, 12, 0, 0, 123000, time.UTC),
	}
}

func discussionTestRows(message models.DiscussionMessage, metadata string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "match_id", "user_id", "chat_id", "role", "content", "metadata", "created_at",
	}).AddRow(message.ID.String(), message.MatchID.String(), message.UserID, message.ChatID,
		string(message.Role), message.Content, []byte(metadata), message.CreatedAt)
}

func TestDiscussionRepositoryConstructor(t *testing.T) {
	db, _ := newDiscussionMock(t)

	repo, err := repositories.NewDiscussionRepository(nil, &repositories.Config{}, repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrNilDB)
	assert.Nil(t, repo)

	repo, err = repositories.NewDiscussionRepository(db, nil, repositoryLogger(t))
	require.ErrorIs(t, err, repositories.ErrNilConfig)
	assert.Nil(t, repo)

	repo, err = repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)
	assert.NotNil(t, repo)
}

func TestDiscussionSaveBindsSuppliedValues(t *testing.T) {
	for _, nilMetadata := range []bool{false, true} {
		t.Run(map[bool]string{false: "nested metadata", true: "nil metadata"}[nilMetadata], func(t *testing.T) {
			db, mock := newDiscussionMock(t)
			repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
			require.NoError(t, err)

			message := discussionTestMessage()
			metadata := `{}`

			if !nilMetadata {
				message.Metadata = map[string]any{"nested": map[string]any{"count": json.Number("9007199254740993")}}
				metadata = `{"nested":{"count":9007199254740993}}`
			}

			mock.ExpectExec(`INSERT INTO discussion_messages .*CAST\(\$7 AS jsonb\)`).
				WithArgs(message.ID, message.MatchID, message.UserID, message.ChatID,
					message.Role, message.Content, []byte(metadata), message.CreatedAt).
				WillReturnResult(sqlmock.NewResult(0, 1))

			require.NoError(t, repo.Save(t.Context(), message))

			if nilMetadata {
				assert.Nil(t, message.Metadata)
			}
		})
	}
}

func TestDiscussionSavePreservesZeroIDAndTimestamp(t *testing.T) {
	db, mock := newDiscussionMock(t)
	repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	message := discussionTestMessage()
	message.ID = uuid.Nil
	message.CreatedAt = time.Time{}
	mock.ExpectExec("INSERT INTO discussion_messages").
		WithArgs(uuid.Nil, message.MatchID, message.UserID, message.ChatID,
			message.Role, message.Content, []byte(`{}`), time.Time{}).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.Save(t.Context(), message))
}

func TestDiscussionSaveEncodingError(t *testing.T) {
	db, _ := newDiscussionMock(t)
	repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	message := discussionTestMessage()
	message.Metadata = map[string]any{"unsupported": make(chan int)}
	err = repo.Save(t.Context(), message)

	var encodingError *json.UnsupportedTypeError
	require.ErrorAs(t, err, &encodingError)
}

func TestDiscussionHistoryMapsNumbersWithoutPrecisionLoss(t *testing.T) {
	db, mock := newDiscussionMock(t)
	repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	message := discussionTestMessage()
	message.Role = models.DiscussionRoleAssistant
	mock.ExpectQuery(`SELECT id, match_id, user_id, chat_id, role, content, metadata, created_at FROM discussion_messages WHERE match_id = \$1 AND user_id = \$2 AND chat_id = \$3 ORDER BY created_at, id`).
		WithArgs(message.MatchID, message.UserID, message.ChatID).
		WillReturnRows(discussionTestRows(message, `{"nested":{"count":9007199254740993},"items":[1.25,true,null]}`))

	history, err := repo.History(t.Context(), message.MatchID, message.UserID, message.ChatID)
	require.NoError(t, err)
	require.Len(t, history, 1)

	message.Metadata = map[string]any{
		"nested": map[string]any{"count": json.Number("9007199254740993")},
		"items":  []any{json.Number("1.25"), true, nil},
	}
	assert.Equal(t, message, history[0])
}

func TestDiscussionHistoryEmpty(t *testing.T) {
	db, mock := newDiscussionMock(t)
	repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	mock.ExpectQuery("SELECT .* FROM discussion_messages").
		WithArgs(uuid.Nil, 1, 2).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	history, err := repo.History(t.Context(), uuid.Nil, 1, 2)
	require.NoError(t, err)
	assert.Equal(t, []models.DiscussionMessage{}, history)
}

func TestDiscussionHistoryRejectsInvalidStoredValues(t *testing.T) {
	for _, tc := range []struct {
		name     string
		metadata string
		role     models.DiscussionRole
	}{
		{name: "null", metadata: "null", role: models.DiscussionRoleUser},
		{name: "array", metadata: "[]", role: models.DiscussionRoleUser},
		{name: "scalar", metadata: `"text"`, role: models.DiscussionRoleUser},
		{name: "malformed", metadata: "{", role: models.DiscussionRoleUser},
		{name: "trailing value", metadata: "{} {}", role: models.DiscussionRoleUser},
		{name: "trailing garbage", metadata: "{} broken", role: models.DiscussionRoleUser},
		{name: "role", metadata: "{}", role: "system"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newDiscussionMock(t)
			repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
			require.NoError(t, err)

			message := discussionTestMessage()
			message.Role = tc.role
			mock.ExpectQuery("SELECT .* FROM discussion_messages").
				WillReturnRows(discussionTestRows(message, tc.metadata))

			history, err := repo.History(t.Context(), message.MatchID, message.UserID, message.ChatID)
			require.Error(t, err)
			assert.Nil(t, history)
		})
	}
}

func TestDiscussionRepositoryPreservesDatabaseErrors(t *testing.T) {
	for _, operation := range []string{"save", "history", "iteration"} {
		t.Run(operation, func(t *testing.T) {
			db, mock := newDiscussionMock(t)
			repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
			require.NoError(t, err)

			failure := &pq.Error{Code: "23505", Constraint: "discussion_messages_one_start"}
			message := discussionTestMessage()

			switch operation {
			case "save":
				mock.ExpectExec("INSERT INTO discussion_messages").WillReturnError(failure)

				err = repo.Save(t.Context(), message)
			case "history":
				mock.ExpectQuery("SELECT .* FROM discussion_messages").WillReturnError(failure)

				_, err = repo.History(t.Context(), message.MatchID, message.UserID, message.ChatID)
			case "iteration":
				mock.ExpectQuery("SELECT .* FROM discussion_messages").
					WillReturnRows(discussionTestRows(message, "{}").RowError(0, failure))
				_, err = repo.History(t.Context(), message.MatchID, message.UserID, message.ChatID)
			}

			require.ErrorIs(t, err, failure)

			var postgresError *pq.Error
			require.ErrorAs(t, err, &postgresError)
			assert.Same(t, failure, postgresError)
		})
	}
}

func TestDiscussionRepositoryCanceledContext(t *testing.T) {
	db, _ := newDiscussionMock(t)
	repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	message := discussionTestMessage()
	require.ErrorIs(t, repo.Save(ctx, message), context.Canceled)

	history, err := repo.History(ctx, message.MatchID, message.UserID, message.ChatID)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, history)
}
