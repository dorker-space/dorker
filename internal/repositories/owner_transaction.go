package repositories

import (
	"context"
	"fmt"

	"github.com/jmoiron/sqlx"
)

const (
	ensureOwnerQuery = `
		INSERT INTO users (id)
		VALUES ($1)
		ON CONFLICT (id) DO NOTHING
	`

	lockOwnerQuery = `
		SELECT id
		FROM users
		WHERE id = $1
		FOR UPDATE
	`
)

// withOwnerTransaction serializes participating profile mutations for one owner.
// Creating the user and executing the callback share a transaction and rollback.
func withOwnerTransaction(ctx context.Context, db *sqlx.DB, userID int, operation func(*sqlx.Tx) error) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin owner transaction: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, ensureOwnerQuery, userID); err != nil {
		return fmt.Errorf("ensure profile owner: %w", err)
	}

	var lockedID int
	if err := tx.GetContext(ctx, &lockedID, lockOwnerQuery, userID); err != nil {
		return fmt.Errorf("lock profile owner: %w", err)
	}

	if err := operation(tx); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit owner transaction: %w", err)
	}

	return nil
}
