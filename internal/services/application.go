package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"dorker/internal/logger"
	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/google/uuid"
)

const maxApplicationQuestionRunes = 16000

// ApplicationPacketRepository defines persistence operations needed by ApplicationService.
type ApplicationPacketRepository interface {
	SavePacket(ctx context.Context, packet *models.ApplicationPacket) (*models.ApplicationPacket, error)
	GetPacketByID(ctx context.Context, packetID int) (*models.ApplicationPacket, error)
	ListPackets(ctx context.Context, matchID uuid.UUID, limit, offset int) ([]models.ApplicationPacket, int, error)
	UpdatePacket(ctx context.Context, packetID int, update models.ApplicationPacketUpdate) (*models.ApplicationPacket, error)
}

// ApplicationGenerator generates cover letters and application answers synchronously.
type ApplicationGenerator interface {
	GenerateSync(ctx context.Context, request models.RequestedGeneration, job models.Job) (*models.GeneratedApplication, error)
}

// ApplicationService orchestrates application material selection, generation, edits, and serialization.
type ApplicationService struct {
	repo       ApplicationPacketRepository
	matches    MatchLookupRepository
	classifier ProfileMaterialClassifier
	profile    LegacyProfileSnapshot
	generator  ApplicationGenerator
	logger     logger.Logger
	locks      *keyedMutex[int]
}

// NewApplicationService constructs an ApplicationService with validated dependencies.
func NewApplicationService(
	repo ApplicationPacketRepository,
	matches MatchLookupRepository,
	classifier ProfileMaterialClassifier,
	profile LegacyProfileSnapshot,
	generator ApplicationGenerator,
	logger logger.Logger,
) (*ApplicationService, error) {
	if repo == nil {
		return nil, ErrNilRepository
	}

	if matches == nil {
		return nil, ErrNilMatchRepository
	}

	if classifier == nil {
		return nil, ErrNilClassifier
	}

	if profile == nil {
		return nil, ErrNilProfileSnapshot
	}

	if generator == nil {
		return nil, ErrNilGenerator
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	return &ApplicationService{
		repo:       repo,
		matches:    matches,
		classifier: classifier,
		profile:    profile,
		generator:  generator,
		logger:     logger,
		locks:      newKeyedMutex[int](),
	}, nil
}

// CreateApplication classifies materials, generates requested outputs, and persists a new draft.
func (s *ApplicationService) CreateApplication(
	ctx context.Context, matchID uuid.UUID, request models.ApplicationGenerationRequest,
) (*models.ApplicationPacket, error) {
	normReq, err := normalizeGenerationRequest(request)
	if err != nil {
		return nil, err
	}

	job, err := s.requireJob(ctx, matchID)
	if err != nil {
		return nil, err
	}

	packet, err := s.classifier.Classify(ctx, job, s.profile)
	if err != nil {
		s.logger.Error("candidate selection failed", "match_id", matchID, "error", err)

		return nil, fmt.Errorf("%w: %w", ErrApplicationGenerationFailed, err)
	}

	packetCopy := cloneApplicationPacket(*packet)
	packetCopy.ID = 0
	packetCopy.MatchID = matchID
	packetCopy.JobID = job.ID

	generated, err := s.generate(ctx, job, packetCopy, normReq)
	if err != nil {
		return nil, err
	}

	packetCopy.CoverLetter = generated.CoverLetter
	packetCopy.Debug = generated.Debug
	packetCopy.Questions = generated.Questions

	if packetCopy.Questions == nil {
		packetCopy.Questions = []models.Question{}
	}

	saved, err := s.repo.SavePacket(ctx, &packetCopy)
	if err != nil {
		return nil, mapApplicationRepositoryError(err)
	}

	return requirePersistedPacket(saved)
}

// ListApplications returns paginated application drafts for matchID ordered newest first.
func (s *ApplicationService) ListApplications(
	ctx context.Context, matchID uuid.UUID, limit, offset int,
) ([]models.ApplicationPacket, int, error) {
	packets, total, err := s.repo.ListPackets(ctx, matchID, limit, offset)
	if err != nil {
		return nil, 0, mapApplicationRepositoryError(err)
	}

	for _, packet := range packets {
		if packet.CreatedAt == nil {
			return nil, 0, ErrUnpersistedApplication
		}
	}

	return packets, total, nil
}

// GetApplication returns a single persisted application draft or ErrApplicationNotFound.
func (s *ApplicationService) GetApplication(
	ctx context.Context, applicationID int,
) (*models.ApplicationPacket, error) {
	return s.requirePacket(ctx, applicationID)
}

// UpdateApplication applies manual edits while serializing writes per application draft.
func (s *ApplicationService) UpdateApplication(
	ctx context.Context, applicationID int, update models.ApplicationPacketUpdate,
) (*models.ApplicationPacket, error) {
	sanitized, err := sanitizeApplicationUpdate(update)
	if err != nil {
		return nil, err
	}

	unlock, err := s.locks.Acquire(ctx, applicationID)
	if err != nil {
		return nil, err
	}

	defer unlock()

	saved, err := s.repo.UpdatePacket(ctx, applicationID, sanitized)
	if err != nil {
		return nil, mapApplicationRepositoryError(err)
	}

	return requirePersistedPacket(saved)
}

// RegenerateApplication reuses saved candidate materials to regenerate only selected sections.
func (s *ApplicationService) RegenerateApplication(
	ctx context.Context, applicationID int, request models.ApplicationGenerationRequest,
) (*models.ApplicationPacket, error) {
	normReq, err := normalizeGenerationRequest(request)
	if err != nil {
		return nil, err
	}

	unlock, err := s.locks.Acquire(ctx, applicationID)
	if err != nil {
		return nil, err
	}

	defer unlock()

	packet, err := s.requirePacket(ctx, applicationID)
	if err != nil {
		return nil, err
	}

	job, err := s.requireJob(ctx, packet.MatchID)
	if err != nil {
		return nil, err
	}

	generated, err := s.generate(ctx, job, cloneApplicationPacket(*packet), normReq)
	if err != nil {
		return nil, err
	}

	patch := models.ApplicationPacketUpdate{}
	if normReq.GenerateCoverLetter {
		patch.CoverLetter = models.Optional[*string]{Set: true, Value: generated.CoverLetter}
	}

	if normReq.GenerateAnswers {
		patch.Questions = models.Optional[[]models.Question]{Set: true, Value: generated.Questions}
	}

	if generated.Debug != nil {
		patch.Debug = models.Optional[*string]{Set: true, Value: generated.Debug}
	}

	saved, err := s.repo.UpdatePacket(ctx, applicationID, patch)
	if err != nil {
		return nil, mapApplicationRepositoryError(err)
	}

	return requirePersistedPacket(saved)
}

func (s *ApplicationService) requireJob(ctx context.Context, matchID uuid.UUID) (models.Job, error) {
	job, err := s.matches.GetJobByMatchID(ctx, matchID)
	if err != nil {
		return models.Job{}, err
	}

	if job == nil {
		return models.Job{}, ErrMatchNotFound
	}

	return cloneJob(*job), nil
}

func (s *ApplicationService) requirePacket(ctx context.Context, applicationID int) (*models.ApplicationPacket, error) {
	packet, err := s.repo.GetPacketByID(ctx, applicationID)
	if err != nil {
		return nil, err
	}

	if packet == nil {
		return nil, ErrApplicationNotFound
	}

	return requirePersistedPacket(packet)
}

func (s *ApplicationService) generate(
	ctx context.Context,
	job models.Job,
	packet models.ApplicationPacket,
	request models.ApplicationGenerationRequest,
) (*models.GeneratedApplication, error) {
	jobCopy := cloneJob(job)
	if request.GenerateAnswers {
		jobCopy.Questions = slices.Clone(request.Questions)
	} else {
		jobCopy.Questions = []string{}
	}

	packetCopy := cloneApplicationPacket(packet)
	jobCopy.Application = &packetCopy

	result, err := s.generator.GenerateSync(ctx, models.RequestedGeneration{
		CoverLetter: request.GenerateCoverLetter,
		Questions:   request.GenerateAnswers,
	}, jobCopy)
	if err != nil {
		s.logger.Error("application generation failed", "match_id", packet.MatchID, "error", err)

		return nil, fmt.Errorf("%w: %w", ErrApplicationGenerationFailed, err)
	}

	validated, err := validateGeneratedOutput(request, result)
	if err != nil {
		s.logger.Error("application generation output invalid", "match_id", packet.MatchID, "error", err)

		return nil, fmt.Errorf("%w: %w", ErrApplicationGenerationFailed, err)
	}

	return validated, nil
}

func normalizeGenerationRequest(
	request models.ApplicationGenerationRequest,
) (models.ApplicationGenerationRequest, error) {
	if !request.GenerateCoverLetter && !request.GenerateAnswers {
		return models.ApplicationGenerationRequest{}, ErrInvalidApplicationGenerationRequest
	}

	if !request.GenerateAnswers {
		return models.ApplicationGenerationRequest{
			GenerateCoverLetter: request.GenerateCoverLetter,
			GenerateAnswers:     false,
			Questions:           []string{},
		}, nil
	}

	if len(request.Questions) == 0 {
		return models.ApplicationGenerationRequest{}, ErrInvalidApplicationGenerationRequest
	}

	normalized := make([]string, len(request.Questions))
	for i, question := range request.Questions {
		trimmed := strings.TrimSpace(question)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > maxApplicationQuestionRunes {
			return models.ApplicationGenerationRequest{}, ErrInvalidApplicationGenerationRequest
		}

		normalized[i] = trimmed
	}

	return models.ApplicationGenerationRequest{
		GenerateCoverLetter: request.GenerateCoverLetter,
		GenerateAnswers:     true,
		Questions:           normalized,
	}, nil
}

func validateGeneratedOutput(
	request models.ApplicationGenerationRequest,
	result *models.GeneratedApplication,
) (*models.GeneratedApplication, error) {
	if result == nil {
		return nil, errors.New("generator returned nil output")
	}

	out := &models.GeneratedApplication{Debug: result.Debug}

	if request.GenerateCoverLetter {
		if result.CoverLetter == nil || strings.TrimSpace(*result.CoverLetter) == "" {
			return nil, errors.New("generator returned empty cover letter")
		}

		letter := *result.CoverLetter
		out.CoverLetter = &letter
	}

	if request.GenerateAnswers {
		if len(result.Questions) != len(request.Questions) {
			return nil, errors.New("generator returned unexpected number of question answers")
		}

		answers := make([]models.Question, len(request.Questions))
		for i, expected := range request.Questions {
			got := result.Questions[i]
			if strings.TrimSpace(got.Question) != expected {
				return nil, errors.New("generator modified question text or ordering")
			}

			if got.Answer == nil || strings.TrimSpace(*got.Answer) == "" {
				return nil, errors.New("generator returned empty question answer")
			}

			answers[i] = models.Question{
				Question: expected,
				Answer:   got.Answer,
			}
		}

		out.Questions = answers
	}

	return out, nil
}

func sanitizeApplicationUpdate(
	update models.ApplicationPacketUpdate,
) (models.ApplicationPacketUpdate, error) {
	if !update.CoverLetter.Set && !update.Questions.Set {
		return models.ApplicationPacketUpdate{}, ErrInvalidApplicationUpdate
	}

	sanitized := models.ApplicationPacketUpdate{
		CoverLetter: update.CoverLetter,
	}

	if update.Questions.Set {
		if update.Questions.Value == nil {
			return models.ApplicationPacketUpdate{}, ErrInvalidApplicationUpdate
		}

		cleaned := make([]models.Question, len(update.Questions.Value))
		for i, item := range update.Questions.Value {
			trimmed := strings.TrimSpace(item.Question)
			if trimmed == "" || utf8.RuneCountInString(trimmed) > maxApplicationQuestionRunes {
				return models.ApplicationPacketUpdate{}, ErrInvalidApplicationUpdate
			}

			cleaned[i] = models.Question{
				Question: trimmed,
				Answer:   item.Answer,
			}
		}

		sanitized.Questions = models.Optional[[]models.Question]{
			Set:   true,
			Value: cleaned,
		}
	}

	return sanitized, nil
}

func requirePersistedPacket(packet *models.ApplicationPacket) (*models.ApplicationPacket, error) {
	if packet == nil || packet.CreatedAt == nil {
		return nil, ErrUnpersistedApplication
	}

	copyPacket := cloneApplicationPacket(*packet)

	return &copyPacket, nil
}

func mapApplicationRepositoryError(err error) error {
	switch {
	case errors.Is(err, repositories.ErrMatchNotFound):
		return ErrMatchNotFound
	case errors.Is(err, repositories.ErrApplicationPacketNotFound):
		return ErrApplicationNotFound
	case errors.Is(err, repositories.ErrNoApplicationPacketChanges),
		errors.Is(err, repositories.ErrNullApplicationQuestions):
		return ErrInvalidApplicationUpdate
	default:
		return err
	}
}
