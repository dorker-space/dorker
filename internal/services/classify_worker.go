package services

import (
	"context"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"
)

const (
	defaultClassificationInterval = time.Hour
	defaultClassificationLookback = 5 * 7 * 24 * time.Hour
	defaultClassificationBatch    = 1000
)

// ClassificationMatchRepository loads un-matched candidate jobs and saves Jev classification results.
type ClassificationMatchRepository interface {
	GetMatchedJobs(ctx context.Context, timeInterval time.Duration, limit int) ([]models.Job, error)
	SaveMatch(ctx context.Context, match models.MatchedJob) (*models.MatchedJob, error)
}

// ClassificationWorkerConfig configures periodic background job classification.
type ClassificationWorkerConfig struct {
	Interval   time.Duration
	Lookback   time.Duration
	BatchLimit int
}

// ClassificationWorker runs sequential non-overlapping Jev job classification batches.
type ClassificationWorker struct {
	matches       ClassificationMatchRepository
	classifier    JobClassifier
	profile       LegacyProfileSnapshot
	summarySignal SummarySignal
	logger        logger.Logger
	interval      time.Duration
	lookback      time.Duration
	batchLimit    int
}

// NewClassificationWorker constructs a ClassificationWorker with validated dependencies and defaults.
func NewClassificationWorker(
	matches ClassificationMatchRepository,
	classifier JobClassifier,
	profile LegacyProfileSnapshot,
	summarySignal SummarySignal,
	logger logger.Logger,
	cfg ClassificationWorkerConfig,
) (*ClassificationWorker, error) {
	if matches == nil {
		return nil, ErrNilMatchRepository
	}

	if classifier == nil {
		return nil, ErrNilClassifier
	}

	if profile == nil {
		return nil, ErrNilProfileSnapshot
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	if cfg.Interval == 0 {
		cfg.Interval = defaultClassificationInterval
	}

	if cfg.Lookback == 0 {
		cfg.Lookback = defaultClassificationLookback
	}

	if cfg.BatchLimit == 0 {
		cfg.BatchLimit = defaultClassificationBatch
	}

	if cfg.Interval <= 0 || cfg.Lookback <= 0 || cfg.BatchLimit <= 0 {
		return nil, ErrInvalidWorkerConfig
	}

	return &ClassificationWorker{
		matches:       matches,
		classifier:    classifier,
		profile:       profile,
		summarySignal: summarySignal,
		logger:        logger,
		interval:      cfg.Interval,
		lookback:      cfg.Lookback,
		batchLimit:    cfg.BatchLimit,
	}, nil
}

// Run executes an immediate classification cycle and repeats after each interval until ctx is canceled.
func (w *ClassificationWorker) Run(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := w.RunCycle(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			w.logger.Error("classification cycle failed; retrying after polling interval", "error", err)
		}

		timer := time.NewTimer(w.interval)
		select {
		case <-ctx.Done():
			timer.Stop()

			return ctx.Err()
		case <-timer.C:
		}
	}
}

// RunCycle fetches candidate jobs and classifies each sequentially until completion or first job error.
func (w *ClassificationWorker) RunCycle(ctx context.Context) error {
	jobs, err := w.matches.GetMatchedJobs(ctx, w.lookback, w.batchLimit)
	if err != nil {
		return err
	}

	w.logger.Info("retrieved candidate jobs from repository", "count", len(jobs))

	for idx, job := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}

		started := time.Now()

		w.logger.Info("processing candidate job", "index", idx+1, "total", len(jobs), "job_id", job.ID, "title", job.Title)

		matched, err := w.classifier.Classify(ctx, job, w.profile)
		if err != nil {
			w.logger.Error("error classifying job", "job_id", job.ID, "error", err)

			return err
		}

		saved, err := w.matches.SaveMatch(ctx, *matched)
		if err != nil {
			w.logger.Error("error saving match", "job_id", job.ID, "error", err)

			return err
		}

		if w.summarySignal != nil && saved.SuitabilityTier != models.Rejected {
			w.summarySignal.Notify()
		}

		w.logger.Info("saved match", "job_id", job.ID, "elapsed", time.Since(started).String(), "tier", saved.SuitabilityTier)
	}

	return nil
}
