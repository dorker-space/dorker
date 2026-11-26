package repositories

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

type DiscussionRepository struct {
	db     *sqlx.DB
	logger logger.Logger
}

func NewDiscussionRepository(db *sqlx.DB, cfg *Config, log logger.Logger) (*DiscussionRepository, error) {
	if db == nil {
		return nil, ErrNilDB
	}

	if cfg == nil {
		return nil, ErrNilConfig
	}

	if log == nil {
		return nil, ErrNilLogger
	}

	return &DiscussionRepository{db: db, logger: log}, nil
}

type discussionMessageRow struct {
	ID        uuid.UUID             `db:"id"`
	MatchID   uuid.UUID             `db:"match_id"`
	UserID    int                   `db:"user_id"`
	ChatID    int                   `db:"chat_id"`
	Role      models.DiscussionRole `db:"role"`
	Content   string                `db:"content"`
	Metadata  []byte                `db:"metadata"`
	CreatedAt time.Time             `db:"created_at"`
}

func discussionMessageFromDomain(message models.DiscussionMessage) (discussionMessageRow, error) {
	metadata := message.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}

	encoded, err := json.Marshal(metadata)
	if err != nil {
		return discussionMessageRow{}, fmt.Errorf("encode discussion metadata: %w", err)
	}

	return discussionMessageRow{
		ID: message.ID, MatchID: message.MatchID,
		UserID: message.UserID, ChatID: message.ChatID,
		Role: message.Role, Content: message.Content,
		Metadata: encoded, CreatedAt: message.CreatedAt,
	}, nil
}

func (row discussionMessageRow) ToDomain() (models.DiscussionMessage, error) {
	if row.Role != models.DiscussionRoleUser && row.Role != models.DiscussionRoleAssistant {
		return models.DiscussionMessage{}, fmt.Errorf("invalid stored discussion role %q", row.Role)
	}

	decoder := json.NewDecoder(bytes.NewReader(row.Metadata))
	decoder.UseNumber()

	var metadata map[string]any
	if err := decoder.Decode(&metadata); err != nil {
		return models.DiscussionMessage{}, fmt.Errorf("decode discussion metadata: %w", err)
	}

	if metadata == nil {
		return models.DiscussionMessage{}, fmt.Errorf("stored discussion metadata must be an object")
	}

	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err != nil {
			return models.DiscussionMessage{}, fmt.Errorf("decode discussion metadata trailing data: %w", err)
		}

		return models.DiscussionMessage{}, fmt.Errorf("stored discussion metadata contains multiple JSON values")
	}

	return models.DiscussionMessage{
		ID: row.ID, MatchID: row.MatchID,
		UserID: row.UserID, ChatID: row.ChatID,
		Role: row.Role, Content: row.Content,
		Metadata: metadata, CreatedAt: row.CreatedAt,
	}, nil
}

const saveDiscussionMessageQuery = `
	INSERT INTO discussion_messages (
		id,
		match_id,
		user_id,
		chat_id,
		role,
		content,
		metadata,
		created_at
	)
	VALUES (
		:id,
		:match_id,
		:user_id,
		:chat_id,
		:role,
		:content,
		CAST(:metadata AS jsonb),
		:created_at
	)
`

func (r *DiscussionRepository) Save(ctx context.Context, message models.DiscussionMessage) error {
	row, err := discussionMessageFromDomain(message)
	if err != nil {
		r.logger.ErrorContext(ctx, "encode discussion message failed", "match_id", message.MatchID, "error", err)

		return err
	}

	if _, err := r.db.NamedExecContext(ctx, saveDiscussionMessageQuery, row); err != nil {
		r.logger.ErrorContext(ctx, "save discussion message failed", "match_id", message.MatchID, "error", err)

		return fmt.Errorf("save discussion message: %w", err)
	}

	return nil
}

const discussionHistoryQuery = `
	SELECT
		id,
		match_id,
		user_id,
		chat_id,
		role,
		content,
		metadata,
		created_at
	FROM discussion_messages
	WHERE match_id = $1 AND user_id = $2 AND chat_id = $3
	ORDER BY created_at, id
`

func (r *DiscussionRepository) History(
	ctx context.Context, matchID uuid.UUID, userID, chatID int,
) ([]models.DiscussionMessage, error) {
	rows := []discussionMessageRow{}
	if err := r.db.SelectContext(ctx, &rows, discussionHistoryQuery, matchID, userID, chatID); err != nil {
		r.logger.ErrorContext(ctx, "read discussion history failed", "match_id", matchID, "error", err)

		return nil, fmt.Errorf("read discussion history: %w", err)
	}

	messages := make([]models.DiscussionMessage, len(rows))
	for i, row := range rows {
		message, err := row.ToDomain()
		if err != nil {
			r.logger.ErrorContext(ctx, "map discussion message failed", "match_id", matchID, "message_id", row.ID, "error", err)

			return nil, fmt.Errorf("map discussion message %s: %w", row.ID, err)
		}

		messages[i] = message
	}

	return messages, nil
}
