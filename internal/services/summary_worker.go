package services

import (
	"context"
	"strings"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/google/uuid"
)

const (
	defaultSummaryPollInterval = 60 * time.Second
	defaultSummaryBatchSize    = 100
)

// SummaryMatchRepository loads pending matches needing summaries and persists generated analytics.
type SummaryMatchRepository interface {
	GetPendingSummaryMatchIDs(ctx context.Context, limit int) ([]uuid.UUID, error)
	GetJobByMatchID(ctx context.Context, matchID uuid.UUID) (*models.Job, error)
	UpdateSummary(ctx context.Context, matchID uuid.UUID, summary models.JobAnalytics) error
}

// SummaryGenerator generates structured engineering summary, pros, and cons for a job posting.
type SummaryGenerator interface {
	Generate(ctx context.Context, job models.Job) (models.JobAnalytics, error)
}

// SummaryWorkerConfig configures polling interval and batch size for SummaryWorker.
type SummaryWorkerConfig struct {
	PollInterval time.Duration
	BatchSize    int
}

// SummaryWorker consumes pending match summaries from PostgreSQL with optional wakeup notifications.
type SummaryWorker struct {
	matches      SummaryMatchRepository
	generator    SummaryGenerator
	logger       logger.Logger
	pollInterval time.Duration
	batchSize    int
	notifyCh     chan struct{}
}

// NewSummaryWorker constructs a SummaryWorker with validated dependencies and positive bounds.
func NewSummaryWorker(
	matches SummaryMatchRepository,
	generator SummaryGenerator,
	logger logger.Logger,
	cfg SummaryWorkerConfig,
) (*SummaryWorker, error) {
	if matches == nil {
		return nil, ErrNilMatchRepository
	}

	if generator == nil {
		return nil, ErrNilGenerator
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	if cfg.PollInterval == 0 {
		cfg.PollInterval = defaultSummaryPollInterval
	}

	if cfg.BatchSize == 0 {
		cfg.BatchSize = defaultSummaryBatchSize
	}

	if cfg.PollInterval <= 0 || cfg.BatchSize <= 0 {
		return nil, ErrInvalidWorkerConfig
	}

	return &SummaryWorker{
		matches:      matches,
		generator:    generator,
		logger:       logger,
		pollInterval: cfg.PollInterval,
		batchSize:    cfg.BatchSize,
		notifyCh:     make(chan struct{}, 1),
	}, nil
}

// Notify signals the summary worker to wake up immediately and check for pending work.
func (w *SummaryWorker) Notify() {
	select {
	case w.notifyCh <- struct{}{}:
	default:
	}
}

// Run drains pending summaries immediately on startup, on notifications, and every poll interval.
func (w *SummaryWorker) Run(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		// Clear pending wakeups before querying so notifications sent during work remain queued.
		w.drainNotify()

		drain, err := w.ProcessPending(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			w.logger.Error("could not retrieve pending summaries; retrying later", "error", err)
		} else if drain {
			continue
		}

		timer := time.NewTimer(w.pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()

			return ctx.Err()
		case <-w.notifyCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// ProcessPending processes up to BatchSize pending summaries and returns true when a full batch succeeded.
func (w *SummaryWorker) ProcessPending(ctx context.Context) (bool, error) {
	matchIDs, err := w.matches.GetPendingSummaryMatchIDs(ctx, w.batchSize)
	if err != nil {
		return false, err
	}

	failed := false

	for _, matchID := range matchIDs {
		if err := ctx.Err(); err != nil {
			return false, err
		}

		if err := w.processMatchSummary(ctx, matchID); err != nil {
			failed = true

			w.logger.Error("summary failed; left pending for retry", "match_id", matchID, "error", err)
		}
	}

	return len(matchIDs) == w.batchSize && !failed, nil
}

func (w *SummaryWorker) processMatchSummary(ctx context.Context, matchID uuid.UUID) error {
	job, err := w.matches.GetJobByMatchID(ctx, matchID)
	if err != nil {
		return err
	}

	if job == nil || job.Match == nil || job.Match.SuitabilityTier == models.Rejected {
		return nil
	}

	if job.Match.JobSummary != nil && strings.TrimSpace(job.Match.JobSummary.Summary) != "" {
		return nil
	}

	summary, err := w.generator.Generate(ctx, *job)
	if err != nil {
		return err
	}

	if err := w.matches.UpdateSummary(ctx, matchID, summary); err != nil {
		return err
	}

	w.logger.Info("summary saved", "match_id", matchID)

	return nil
}

func (w *SummaryWorker) drainNotify() {
	select {
	case <-w.notifyCh:
	default:
	}
}
