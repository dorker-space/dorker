package services_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/services"
	"dorker/internal/services/mocks"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestClassificationWorkerCycleAndRun(t *testing.T) {
	matches := mocks.NewMockClassificationMatchRepository(t)
	classifier := mocks.NewMockJobClassifier(t)
	profile := mocks.NewMockLegacyProfileSnapshot(t)
	signal := mocks.NewMockSummarySignal(t)
	logger := logmocks.NewMockLogger(t)

	_, err := services.NewClassificationWorker(matches, classifier, profile, signal, logger, services.ClassificationWorkerConfig{
		Interval: -time.Second,
	})
	require.ErrorIs(t, err, services.ErrInvalidWorkerConfig)

	worker, err := services.NewClassificationWorker(matches, classifier, profile, signal, logger, services.ClassificationWorkerConfig{
		Interval:   20 * time.Millisecond,
		Lookback:   24 * time.Hour,
		BatchLimit: 10,
	})
	require.NoError(t, err)

	job1 := models.Job{ID: "job-1", Title: "Suitable Job"}
	job2 := models.Job{ID: "job-2", Title: "Rejected Job"}
	match1 := &models.MatchedJob{ID: uuid.New(), JobID: "job-1", SuitabilityTier: models.Suitable}
	match2 := &models.MatchedJob{ID: uuid.New(), JobID: "job-2", SuitabilityTier: models.Rejected}

	matches.EXPECT().GetMatchedJobs(t.Context(), 24*time.Hour, 10).Return([]models.Job{job1, job2}, nil).Once()
	classifier.EXPECT().Classify(t.Context(), job1, profile).Return(match1, nil).Once()
	matches.EXPECT().SaveMatch(t.Context(), *match1).Return(match1, nil).Once()
	signal.EXPECT().Notify().Once()
	classifier.EXPECT().Classify(t.Context(), job2, profile).Return(match2, nil).Once()
	matches.EXPECT().SaveMatch(t.Context(), *match2).Return(match2, nil).Once()
	logger.EXPECT().Info(mock.Anything, mock.Anything).Maybe()

	require.NoError(t, worker.RunCycle(t.Context()))

	// Run retries after a cycle failure and stops cleanly on context cancellation.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var cycles atomic.Int32

	matches.EXPECT().GetMatchedJobs(ctx, 24*time.Hour, 10).RunAndReturn(func(_ context.Context, _ time.Duration, _ int) ([]models.Job, error) {
		if cycles.Add(1) == 1 {
			return nil, errors.New("db temporarily down")
		}

		cancel()

		return []models.Job{}, nil
	}).Times(2)
	logger.EXPECT().Error("classification cycle failed; retrying after polling interval", mock.MatchedBy(func(args []any) bool {
		return len(args) == 2 && args[0] == "error"
	})).Once()

	err = worker.Run(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, int32(2), cycles.Load())
}

func TestSummaryWorkerProcessPendingAndNotifyWakeup(t *testing.T) {
	matches := mocks.NewMockSummaryMatchRepository(t)
	generator := mocks.NewMockSummaryGenerator(t)
	logger := logmocks.NewMockLogger(t)

	_, err := services.NewSummaryWorker(matches, generator, logger, services.SummaryWorkerConfig{BatchSize: -1})
	require.ErrorIs(t, err, services.ErrInvalidWorkerConfig)

	worker, err := services.NewSummaryWorker(matches, generator, logger, services.SummaryWorkerConfig{
		PollInterval: 5 * time.Second,
		BatchSize:    2,
	})
	require.NoError(t, err)

	id1 := uuid.New()
	id2 := uuid.New()
	id3 := uuid.New()

	// 1. Full batch succeeds -> returns drain=true; skips rejected/already summarized.
	job1 := models.Job{ID: "j1", Title: "Role 1", Match: &models.MatchedJob{ID: id1, SuitabilityTier: models.Suitable}}
	job2 := models.Job{ID: "j2", Title: "Role 2", Match: &models.MatchedJob{ID: id2, SuitabilityTier: models.Rejected}}
	summary1 := models.JobAnalytics{Summary: "S1", Pros: "P1", Cons: "C1"}

	matches.EXPECT().GetPendingSummaryMatchIDs(t.Context(), 2).Return([]uuid.UUID{id1, id2}, nil).Once()
	matches.EXPECT().GetJobByMatchID(t.Context(), id1).Return(&job1, nil).Once()
	generator.EXPECT().Generate(t.Context(), job1).Return(summary1, nil).Once()
	matches.EXPECT().UpdateSummary(t.Context(), id1, summary1).Return(nil).Once()
	logger.EXPECT().Info("summary saved", []any{"match_id", id1}).Once()
	matches.EXPECT().GetJobByMatchID(t.Context(), id2).Return(&job2, nil).Once()

	drain, err := worker.ProcessPending(t.Context())
	require.NoError(t, err)
	assert.True(t, drain)

	// 2. Partial batch with failure logs error, continues remaining items, and returns drain=false.
	job3 := models.Job{ID: "j3", Title: "Role 3", Match: &models.MatchedJob{ID: id3, SuitabilityTier: models.Runway}}
	summary3 := models.JobAnalytics{Summary: "S3", Pros: "P3", Cons: "C3"}

	matches.EXPECT().GetPendingSummaryMatchIDs(t.Context(), 2).Return([]uuid.UUID{id1, id3}, nil).Once()
	matches.EXPECT().GetJobByMatchID(t.Context(), id1).Return(&job1, nil).Once()
	generator.EXPECT().Generate(t.Context(), job1).Return(models.JobAnalytics{}, errors.New("rate limited")).Once()
	logger.EXPECT().Error("summary failed; left pending for retry", mock.MatchedBy(func(args []any) bool {
		return len(args) == 4 && args[0] == "match_id" && args[1] == id1 && args[2] == "error"
	})).Once()
	matches.EXPECT().GetJobByMatchID(t.Context(), id3).Return(&job3, nil).Once()
	generator.EXPECT().Generate(t.Context(), job3).Return(summary3, nil).Once()
	matches.EXPECT().UpdateSummary(t.Context(), id3, summary3).Return(nil).Once()
	logger.EXPECT().Info("summary saved", []any{"match_id", id3}).Once()

	drain, err = worker.ProcessPending(t.Context())
	require.NoError(t, err)
	assert.False(t, drain)

	// 3. Notify called during ProcessPending immediately wakes the next Run iteration without waiting PollInterval.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	var polls atomic.Int32

	matches.EXPECT().GetPendingSummaryMatchIDs(ctx, 2).RunAndReturn(func(_ context.Context, _ int) ([]uuid.UUID, error) {
		if polls.Add(1) == 1 {
			worker.Notify()

			return []uuid.UUID{}, nil
		}

		cancel()

		return []uuid.UUID{}, nil
	}).Times(2)

	err = worker.Run(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, int32(2), polls.Load())
}
