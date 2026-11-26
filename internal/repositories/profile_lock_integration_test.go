//go:build integration

package repositories_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type profileOwnerResult struct {
	profile *models.UserProfile
	err     error
}

func profileOwnerTransaction(t *testing.T) (*sqlx.Tx, int) {
	t.Helper()

	tx, err := repositoryTestDB.BeginTxx(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	var pid int
	require.NoError(t, tx.GetContext(t.Context(), &pid, `SELECT pg_backend_pid()`))

	return tx, pid
}

func waitForProfileOwnerLock(t *testing.T, blockerPID int) {
	t.Helper()

	require.Eventually(t, func() bool {
		var blocked bool

		err := repositoryTestDB.GetContext(t.Context(), &blocked, `
			SELECT EXISTS (
				SELECT 1
				FROM pg_stat_activity
				WHERE datname = current_database()
				  AND $1 = ANY(pg_blocking_pids(pid))
			)
		`, blockerPID)

		return err == nil && blocked
	}, 3*time.Second, 10*time.Millisecond, "profile operation never waited for its owner lock")
}

func receiveProfileOwnerResult(t *testing.T, results <-chan profileOwnerResult) profileOwnerResult {
	t.Helper()

	select {
	case result := <-results:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("profile operation did not finish after releasing its owner lock")

		return profileOwnerResult{}
	}
}

func TestProfileOwnerBootstrapSerializationIntegration(t *testing.T) {
	resetRepositoryTestDB(t)

	repo, err := repositories.NewProfileRepository(repositoryTestDB, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	tx, pid := profileOwnerTransaction(t)
	_, err = tx.ExecContext(t.Context(), `INSERT INTO users (id, name) VALUES (71, 'Existing owner')`)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	results := make(chan profileOwnerResult, 1)

	go func() {
		profile, err := repo.GetProfile(ctx, 71)
		results <- profileOwnerResult{profile: profile, err: err}
	}()

	// The uncommitted initial insert must serialize another bootstrap for this owner.
	waitForProfileOwnerLock(t, pid)

	other, err := repo.GetProfile(ctx, 72)
	require.NoError(t, err)
	require.NotNil(t, other)
	assert.Equal(t, 72, other.ID)

	select {
	case result := <-results:
		t.Fatalf("same-owner operation escaped its lock: %v", result.err)
	default:
	}

	require.NoError(t, tx.Commit())
	result := receiveProfileOwnerResult(t, results)
	require.NoError(t, result.err)
	require.NotNil(t, result.profile)
	require.NotNil(t, result.profile.Name)
	assert.Equal(t, "Existing owner", *result.profile.Name)

	var count int
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &count, `SELECT count(*) FROM users WHERE id = 71`))
	assert.Equal(t, 1, count)
}

func TestProfileOwnerLockCancellationIntegration(t *testing.T) {
	resetRepositoryTestDB(t)

	repo, err := repositories.NewProfileRepository(repositoryTestDB, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	_, err = repositoryTestDB.ExecContext(t.Context(), `INSERT INTO users (id) VALUES (73)`)
	require.NoError(t, err)

	tx, pid := profileOwnerTransaction(t)

	var lockedID int
	require.NoError(t, tx.GetContext(t.Context(), &lockedID, `SELECT id FROM users WHERE id = 73 FOR UPDATE`))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	results := make(chan profileOwnerResult, 1)

	go func() {
		profile, err := repo.GetProfile(ctx, 73)
		results <- profileOwnerResult{profile: profile, err: err}
	}()

	waitForProfileOwnerLock(t, pid)
	cancel()

	result := receiveProfileOwnerResult(t, results)
	require.Error(t, result.err)
	assert.Nil(t, result.profile)

	var pgErr *pq.Error

	canceled := errors.Is(result.err, context.Canceled) ||
		(errors.As(result.err, &pgErr) && pgErr.SQLState() == "57014")
	assert.True(t, canceled, "unexpected cancellation error: %v", result.err)

	// Canceling the waiting operation must not release the other transaction's lock.
	require.NoError(t, tx.GetContext(t.Context(), &lockedID, `SELECT id FROM users WHERE id = 73`))
	assert.Equal(t, 73, lockedID)
}
