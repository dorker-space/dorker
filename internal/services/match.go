package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"dorker/internal/logger"
	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/google/uuid"
)

const maxReportMessageRunes = 16000

// MatchLookupRepository fetches hydrated matched jobs by match ID.
type MatchLookupRepository interface {
	GetJobByMatchID(ctx context.Context, matchID uuid.UUID) (*models.Job, error)
}

// MatchRepository defines persistence operations required by MatchService.
type MatchRepository interface {
	GetMatches(ctx context.Context, tiers []models.SuitabilityTier, statuses []string, limit, offset int) ([]models.Job, int, error)
	GetApplicationMatches(ctx context.Context, tiers []models.SuitabilityTier, statuses []string, limit, offset int) ([]models.Job, int, error)
	GetJobByMatchID(ctx context.Context, matchID uuid.UUID) (*models.Job, error)
	GetLatestMatchByJobID(ctx context.Context, jobID string) (*models.Job, error)
	GetMatchesStats(ctx context.Context, pipelineStatuses []string) (models.MatchCounts, error)
	GetMatchDebug(ctx context.Context, matchID uuid.UUID) (*string, error)
	ReportMatch(ctx context.Context, matchID uuid.UUID, message string) error
	UpdatePipelineStatus(ctx context.Context, matchID uuid.UUID, status models.PipelineStatus) error
}

// MatchService exposes match queries, statistics, reporting, and pipeline status updates.
type MatchService struct {
	repo   MatchRepository
	logger logger.Logger
}

// NewMatchService constructs a MatchService with validated dependencies.
func NewMatchService(repo MatchRepository, logger logger.Logger) (*MatchService, error) {
	if repo == nil {
		return nil, ErrNilRepository
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	return &MatchService{
		repo:   repo,
		logger: logger,
	}, nil
}

// ListMatches returns paginated matches filtered by optional suitability tiers and pipeline statuses.
func (s *MatchService) ListMatches(
	ctx context.Context,
	tiers []models.SuitabilityTier,
	statuses []models.PipelineStatus,
	limit, offset int,
) ([]models.MatchedJob, int, error) {
	jobs, total, err := s.repo.GetMatches(ctx, tiers, pipelineStatusStrings(statuses), limit, offset)
	if err != nil {
		s.logger.ErrorContext(ctx, "list matches failed", "error", err)

		return nil, 0, err
	}

	matches, err := extractPersistedMatches(jobs)
	if err != nil {
		return nil, 0, err
	}

	return matches, total, nil
}

// ListApplicationMatches returns paginated matches qualifying for application tracking.
func (s *MatchService) ListApplicationMatches(
	ctx context.Context,
	tiers []models.SuitabilityTier,
	statuses []models.PipelineStatus,
	limit, offset int,
) ([]models.MatchedJob, int, error) {
	jobs, total, err := s.repo.GetApplicationMatches(ctx, tiers, pipelineStatusStrings(statuses), limit, offset)
	if err != nil {
		s.logger.ErrorContext(ctx, "list application matches failed", "error", err)

		return nil, 0, err
	}

	matches, err := extractPersistedMatches(jobs)
	if err != nil {
		return nil, 0, err
	}

	return matches, total, nil
}

// GetMatchByID returns the persisted match for matchID or ErrMatchNotFound.
func (s *MatchService) GetMatchByID(ctx context.Context, matchID uuid.UUID) (*models.MatchedJob, error) {
	job, err := s.repo.GetJobByMatchID(ctx, matchID)
	if err != nil {
		return nil, err
	}

	if job == nil {
		return nil, ErrMatchNotFound
	}

	match, err := extractPersistedMatch(*job)
	if err != nil {
		return nil, err
	}

	return &match, nil
}

// GetMatchByJobID returns the latest persisted match for jobID or ErrMatchNotFound.
func (s *MatchService) GetMatchByJobID(ctx context.Context, jobID string) (*models.MatchedJob, error) {
	job, err := s.repo.GetLatestMatchByJobID(ctx, jobID)
	if err != nil {
		return nil, err
	}

	if job == nil {
		return nil, ErrMatchNotFound
	}

	match, err := extractPersistedMatch(*job)
	if err != nil {
		return nil, err
	}

	return &match, nil
}

// GetCounts returns per-tier counts across optional pipeline statuses.
func (s *MatchService) GetCounts(
	ctx context.Context, statuses []models.PipelineStatus,
) (models.MatchCounts, error) {
	return s.repo.GetMatchesStats(ctx, pipelineStatusStrings(statuses))
}

// GetDebug returns the raw match debug JSON or ErrMatchNotFound.
func (s *MatchService) GetDebug(ctx context.Context, matchID uuid.UUID) (*string, error) {
	debug, err := s.repo.GetMatchDebug(ctx, matchID)
	if err != nil {
		return nil, mapMatchRepositoryError(err)
	}

	return debug, nil
}

// Report records user feedback on a match after validating message bounds.
func (s *MatchService) Report(ctx context.Context, matchID uuid.UUID, text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > maxReportMessageRunes {
		return ErrInvalidReportMessage
	}

	if err := s.repo.ReportMatch(ctx, matchID, trimmed); err != nil {
		return mapMatchRepositoryError(err)
	}

	return nil
}

// UpdatePipelineStatus transitions a match's application pipeline status.
func (s *MatchService) UpdatePipelineStatus(
	ctx context.Context, matchID uuid.UUID, status models.PipelineStatus,
) error {
	if !isValidPipelineStatus(status) {
		return fmt.Errorf("invalid pipeline status %q", status)
	}

	if err := s.repo.UpdatePipelineStatus(ctx, matchID, status); err != nil {
		return mapMatchRepositoryError(err)
	}

	return nil
}

func pipelineStatusStrings(statuses []models.PipelineStatus) []string {
	if statuses == nil {
		return nil
	}

	values := make([]string, len(statuses))
	for i, status := range statuses {
		values[i] = string(status)
	}

	return values
}

func extractPersistedMatches(jobs []models.Job) ([]models.MatchedJob, error) {
	matches := make([]models.MatchedJob, 0, len(jobs))
	for _, job := range jobs {
		match, err := extractPersistedMatch(job)
		if err != nil {
			return nil, err
		}

		matches = append(matches, match)
	}

	return matches, nil
}

func extractPersistedMatch(job models.Job) (models.MatchedJob, error) {
	if job.Match == nil || job.Match.CreatedAt == nil {
		return models.MatchedJob{}, ErrUnpersistedMatch
	}

	match := *job.Match
	if match.UpdatedAt == nil {
		match.UpdatedAt = match.CreatedAt
	}

	return match, nil
}

func mapMatchRepositoryError(err error) error {
	switch {
	case errors.Is(err, repositories.ErrMatchNotFound):
		return ErrMatchNotFound
	case errors.Is(err, repositories.ErrEmptyReportMessage):
		return ErrInvalidReportMessage
	default:
		return err
	}
}

func isValidPipelineStatus(status models.PipelineStatus) bool {
	switch status {
	case models.Pending, models.Applied, models.Interviewing, models.Offer,
		models.Declined, models.Ignored, models.Skipped,
		models.RejectedEarly, models.RejectedLate, models.Ghosted:
		return true
	default:
		return false
	}
}
