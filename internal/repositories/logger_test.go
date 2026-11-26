package repositories_test

import (
	"errors"
	"io"
	"log/slog"
	"testing"

	"dorker/internal/logger"
	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/repositories"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func repositoryLogger(t *testing.T) logger.Logger {
	t.Helper()

	log, err := logger.New(slog.NewJSONHandler(io.Discard, nil))
	require.NoError(t, err)

	return log
}

func TestRepositoryConstructorsRejectNilLogger(t *testing.T) {
	db, _ := newJobMock(t)
	cfg := &repositories.Config{}

	for name, construct := range map[string]func() error{
		"job": func() error {
			_, err := repositories.NewJobRepository(db, cfg, nil)

			return err
		},
		"match": func() error {
			_, err := repositories.NewMatchRepository(db, cfg, nil)

			return err
		},
		"application": func() error {
			_, err := repositories.NewApplicationPacketRepository(db, cfg, nil)

			return err
		},
		"discussion": func() error {
			_, err := repositories.NewDiscussionRepository(db, cfg, nil)

			return err
		},
		"profile": func() error {
			_, err := repositories.NewProfileRepository(db, cfg, nil)

			return err
		},
		"legacy XML": func() error {
			_, err := repositories.NewLegacyXMLProfileRepository("profile.xml", nil)

			return err
		},
		"legacy XML bytes": func() error {
			_, err := repositories.NewLegacyXMLProfileRepositoryFromBytes([]byte("<profile/>"), nil)

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, construct(), repositories.ErrNilLogger)
		})
	}
}

func TestRepositoryReusesInjectedContextLogger(t *testing.T) {
	db, mock := newDiscussionMock(t)
	log := logmocks.NewMockLogger(t)
	repo, err := repositories.NewDiscussionRepository(db, &repositories.Config{}, log)
	require.NoError(t, err)

	matchID := uuid.New()
	failure := errors.New("database unavailable")
	mock.ExpectQuery("SELECT").WithArgs(matchID, 17, 17).WillReturnError(failure)
	log.EXPECT().ErrorContext(t.Context(), "read discussion history failed", []any{"match_id", matchID, "error", failure}).Once()

	_, err = repo.History(t.Context(), matchID, 17, 17)
	require.ErrorIs(t, err, failure)
}
