package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/google/uuid"
)

// JobRepository defines job persistence operations needed by JobService.
type JobRepository interface {
	ListJobs(ctx context.Context, limit, offset int) ([]models.Job, int, error)
	GetJobByID(ctx context.Context, jobID string) (*models.Job, error)
	SaveJob(ctx context.Context, job models.ScrapedJob) (*models.Job, error)
}

// JobMatchRepository defines match persistence operations needed when scraping a live job.
type JobMatchRepository interface {
	SaveMatch(ctx context.Context, match models.MatchedJob) (*models.MatchedJob, error)
	GetJobByMatchID(ctx context.Context, matchID uuid.UUID) (*models.Job, error)
}

// JobScraper fetches and normalizes a live job posting URL into a ScrapedJob.
type JobScraper interface {
	Scrape(ctx context.Context, rawURL string) (models.ScrapedJob, error)
}

// SummarySignal notifies an asynchronous summary worker that new pending work may exist.
type SummarySignal interface {
	Notify()
}

// JobServiceOption configures optional dependencies on JobService.
type JobServiceOption func(*JobService) error

// WithJobScraping enables live URL scraping, Jev classification, and optional summary signaling.
func WithJobScraping(
	matches JobMatchRepository,
	classifier JobClassifier,
	profile LegacyProfileSnapshot,
	scraper JobScraper,
	summarySignal SummarySignal,
) JobServiceOption {
	return func(s *JobService) error {
		if matches == nil {
			return ErrNilMatchRepository
		}

		if classifier == nil {
			return ErrNilClassifier
		}

		if profile == nil {
			return ErrNilProfileSnapshot
		}

		if scraper == nil {
			return ErrJobScraperNotConfigured
		}

		s.matches = matches
		s.classifier = classifier
		s.profile = profile
		s.scraper = scraper
		s.summarySignal = summarySignal

		return nil
	}
}

// JobService provides job listing, lookup, and live URL scraping + classification.
type JobService struct {
	repo          JobRepository
	matches       JobMatchRepository
	classifier    JobClassifier
	profile       LegacyProfileSnapshot
	scraper       JobScraper
	summarySignal SummarySignal
	logger        logger.Logger
}

// NewJobService constructs a JobService with optional live scraping capabilities.
func NewJobService(repo JobRepository, logger logger.Logger, opts ...JobServiceOption) (*JobService, error) {
	if repo == nil {
		return nil, ErrNilRepository
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	service := &JobService{
		repo:   repo,
		logger: logger,
	}

	for _, opt := range opts {
		if opt == nil {
			continue
		}

		if err := opt(service); err != nil {
			return nil, err
		}
	}

	return service, nil
}

// ListJobs returns paginated jobs after verifying required metadata invariants.
func (s *JobService) ListJobs(ctx context.Context, limit, offset int) ([]models.Job, int, error) {
	jobs, total, err := s.repo.ListJobs(ctx, limit, offset)
	if err != nil {
		return nil, 0, err
	}

	for _, job := range jobs {
		if err := validateJobMetadata(job); err != nil {
			return nil, 0, err
		}
	}

	return jobs, total, nil
}

// GetJobByID returns the job for jobID or ErrJobNotFound when absent.
func (s *JobService) GetJobByID(ctx context.Context, jobID string) (*models.Job, error) {
	job, err := s.repo.GetJobByID(ctx, jobID)
	if err != nil {
		return nil, err
	}

	if job == nil {
		return nil, ErrJobNotFound
	}

	if err := validateJobMetadata(*job); err != nil {
		return nil, err
	}

	return job, nil
}

// ScrapeJob scrapes rawURL, persists the job, classifies it via Jev, and returns the job and match.
func (s *JobService) ScrapeJob(
	ctx context.Context, rawURL string,
) (*models.Job, *models.MatchedJob, error) {
	if s.scraper == nil || s.matches == nil || s.classifier == nil || s.profile == nil {
		return nil, nil, ErrJobScraperNotConfigured
	}

	scraped, err := s.scraper.Scrape(ctx, rawURL)
	if err != nil {
		var loginWall *LoginWallError
		if errors.As(err, &loginWall) {
			s.logger.Warn("login wall blocked job URL", "url", rawURL, "error", err)

			return nil, nil, err
		}

		s.logger.Error("failed to scrape job URL", "url", rawURL, "error", err)

		return nil, nil, fmt.Errorf("%w: %w", ErrJobScrapeFailed, err)
	}

	savedJob, err := s.repo.SaveJob(ctx, scraped)
	if err != nil {
		return nil, nil, err
	}

	if err := validateJobMetadata(*savedJob); err != nil {
		return nil, nil, err
	}

	matchedJob, err := s.classifier.Classify(ctx, *savedJob, s.profile)
	if err != nil {
		s.logger.Error("failed to classify scraped job", "job_id", savedJob.ID, "error", err)

		return nil, nil, fmt.Errorf("%w: %w", ErrJobScrapeFailed, err)
	}

	persistedMatch, err := s.saveAndReloadMatch(ctx, *matchedJob)
	if err != nil {
		return nil, nil, err
	}

	return savedJob, persistedMatch, nil
}

func (s *JobService) saveAndReloadMatch(
	ctx context.Context, matched models.MatchedJob,
) (*models.MatchedJob, error) {
	savedMatch, err := s.matches.SaveMatch(ctx, matched)
	if err != nil {
		return nil, err
	}

	if s.summarySignal != nil && savedMatch.SuitabilityTier != models.Rejected {
		s.summarySignal.Notify()
	}

	persistedMatch := savedMatch

	if hydrated, lookupErr := s.matches.GetJobByMatchID(ctx, savedMatch.ID); lookupErr == nil && hydrated != nil && hydrated.Match != nil {
		persistedMatch = hydrated.Match
	}

	if persistedMatch.CreatedAt == nil {
		now := time.Now().UTC()
		persistedMatch.CreatedAt = &now
	}

	if persistedMatch.UpdatedAt == nil {
		persistedMatch.UpdatedAt = persistedMatch.CreatedAt
	}

	return persistedMatch, nil
}

func validateJobMetadata(job models.Job) error {
	if job.URL == nil || job.ATS == nil {
		return ErrIncompleteJobMetadata
	}

	return nil
}

func cloneJob(job models.Job) models.Job {
	copyJob := job
	copyJob.Questions = slices.Clone(job.Questions)

	if job.Company != nil {
		company := *job.Company
		copyJob.Company = &company
	}

	if job.Match != nil {
		match := *job.Match
		if job.Match.JobSummary != nil {
			summary := *job.Match.JobSummary
			match.JobSummary = &summary
		}

		copyJob.Match = &match
	}

	if job.Application != nil {
		packet := cloneApplicationPacket(*job.Application)
		copyJob.Application = &packet
	}

	return copyJob
}

func cloneApplicationPacket(packet models.ApplicationPacket) models.ApplicationPacket {
	copyPacket := packet
	copyPacket.Questions = slices.Clone(packet.Questions)
	copyPacket.Materials = slices.Clone(packet.Materials)

	return copyPacket
}
