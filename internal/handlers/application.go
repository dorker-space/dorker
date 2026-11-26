package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"
	"dorker/internal/services"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const detailAppGenFailed = "Application generation failed."

// ApplicationService defines domain operations consumed by ApplicationHandler.
type ApplicationService interface {
	CreateApplication(ctx context.Context, matchID uuid.UUID, req models.ApplicationGenerationRequest) (*models.ApplicationPacket, error)
	ListApplications(ctx context.Context, matchID uuid.UUID, limit, offset int) ([]models.ApplicationPacket, int, error)
	GetApplication(ctx context.Context, applicationID int) (*models.ApplicationPacket, error)
	UpdateApplication(ctx context.Context, applicationID int, update models.ApplicationPacketUpdate) (*models.ApplicationPacket, error)
	RegenerateApplication(ctx context.Context, applicationID int, req models.ApplicationGenerationRequest) (*models.ApplicationPacket, error)
}

// ApplicationQuestionResponse serializes one question/answer pair in an application packet.
type ApplicationQuestionResponse struct {
	Question string  `json:"question"`
	Answer   *string `json:"answer"`
}

// ApplicationResponse serializes an application packet using the HTTP contract shape.
type ApplicationResponse struct {
	ID          int                           `json:"id"`
	MatchID     uuid.UUID                     `json:"match_id"`
	JobID       string                        `json:"job_id"`
	CoverLetter *string                       `json:"cover_letter"`
	Questions   []ApplicationQuestionResponse `json:"questions"`
	CreatedAt   *time.Time                    `json:"created_at"`
	UpdatedAt   *time.Time                    `json:"updated_at"`
}

// ApplicationsResponse serializes a paginated list of application packets.
type ApplicationsResponse struct {
	Applications []ApplicationResponse `json:"applications"`
	Total        int                   `json:"total"`
	Limit        int                   `json:"limit"`
	Offset       int                   `json:"offset"`
}

// ApplicationResponseFromDomain converts a domain ApplicationPacket into an HTTP ApplicationResponse DTO.
func ApplicationResponseFromDomain(packet models.ApplicationPacket) ApplicationResponse {
	questions := make([]ApplicationQuestionResponse, len(packet.Questions))
	for i, q := range packet.Questions {
		questions[i] = ApplicationQuestionResponse{
			Question: q.Question,
			Answer:   q.Answer,
		}
	}

	return ApplicationResponse{
		ID:          packet.ID,
		MatchID:     packet.MatchID,
		JobID:       packet.JobID,
		CoverLetter: packet.CoverLetter,
		Questions:   questions,
		CreatedAt:   packet.CreatedAt,
		UpdatedAt:   packet.UpdatedAt,
	}
}

type rawGenerationRequest struct {
	GenerateCoverLetter json.RawMessage `json:"generate_cover_letter"`
	GenerateAnswers     json.RawMessage `json:"generate_answers"`
	Questions           json.RawMessage `json:"questions"`
}

func decodeGenerationRequest(r io.Reader) (models.ApplicationGenerationRequest, error) {
	var raw rawGenerationRequest
	if err := DecodeStrictJSON(r, &raw); err != nil {
		return models.ApplicationGenerationRequest{}, err
	}

	genCoverLetter, err := decodeBoolDefault(raw.GenerateCoverLetter, true)
	if err != nil {
		return models.ApplicationGenerationRequest{}, err
	}

	genAnswers, err := decodeBoolDefault(raw.GenerateAnswers, true)
	if err != nil {
		return models.ApplicationGenerationRequest{}, err
	}

	questions, err := decodeQuestionTexts(raw.Questions)
	if err != nil {
		return models.ApplicationGenerationRequest{}, err
	}

	if !genCoverLetter && !genAnswers {
		return models.ApplicationGenerationRequest{}, fmt.Errorf("%w: select cover letter or answer generation", ErrInvalidPayload)
	}

	if genAnswers && len(questions) == 0 {
		return models.ApplicationGenerationRequest{}, fmt.Errorf("%w: supply at least one question", ErrInvalidPayload)
	}

	return models.ApplicationGenerationRequest{
		GenerateCoverLetter: genCoverLetter,
		GenerateAnswers:     genAnswers,
		Questions:           questions,
	}, nil
}

func decodeBoolDefault(raw json.RawMessage, fallback bool) (bool, error) {
	if len(raw) == 0 {
		return fallback, nil
	}

	if isJSONNull(raw) {
		return false, fmt.Errorf("%w: boolean field cannot be null", ErrInvalidPayload)
	}

	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, fmt.Errorf("%w: invalid boolean value", ErrInvalidPayload)
	}

	return value, nil
}

func decodeQuestionTexts(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}

	if isJSONNull(raw) {
		return nil, fmt.Errorf("%w: questions cannot be null", ErrInvalidPayload)
	}

	var items []*string
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return nil, fmt.Errorf("%w: invalid questions list", ErrInvalidPayload)
	}

	questions := make([]string, 0, len(items))

	for _, item := range items {
		if item == nil {
			return nil, fmt.Errorf("%w: question cannot be null", ErrInvalidPayload)
		}

		trimmed, err := validateTrimmedText(*item)
		if err != nil {
			return nil, err
		}

		questions = append(questions, trimmed)
	}

	return questions, nil
}

type rawApplicationPatch struct {
	CoverLetter json.RawMessage `json:"cover_letter"`
	Questions   json.RawMessage `json:"questions"`
}

type rawPatchQuestion struct {
	Question *string `json:"question"`
	Answer   *string `json:"answer"`
}

func decodeApplicationPatch(r io.Reader) (models.ApplicationPacketUpdate, error) {
	var raw rawApplicationPatch
	if err := DecodeStrictJSON(r, &raw); err != nil {
		return models.ApplicationPacketUpdate{}, err
	}

	if len(raw.CoverLetter) == 0 && len(raw.Questions) == 0 {
		return models.ApplicationPacketUpdate{}, fmt.Errorf("%w: supply at least one draft field", ErrInvalidPayload)
	}

	var update models.ApplicationPacketUpdate

	if len(raw.CoverLetter) > 0 {
		if isJSONNull(raw.CoverLetter) {
			update.CoverLetter = models.Optional[*string]{Set: true, Value: nil}
		} else {
			var letter string
			if err := json.Unmarshal(raw.CoverLetter, &letter); err != nil {
				return models.ApplicationPacketUpdate{}, fmt.Errorf("%w: invalid cover letter", ErrInvalidPayload)
			}

			update.CoverLetter = models.Optional[*string]{Set: true, Value: &letter}
		}
	}

	if len(raw.Questions) > 0 {
		questions, err := decodePatchQuestions(raw.Questions)
		if err != nil {
			return models.ApplicationPacketUpdate{}, err
		}

		update.Questions = models.Optional[[]models.Question]{Set: true, Value: questions}
	}

	return update, nil
}

func decodePatchQuestions(raw json.RawMessage) ([]models.Question, error) {
	if isJSONNull(raw) {
		return nil, fmt.Errorf("%w: questions cannot be null", ErrInvalidPayload)
	}

	var elements []json.RawMessage
	if err := json.Unmarshal(raw, &elements); err != nil || elements == nil {
		return nil, fmt.Errorf("%w: questions must be a list", ErrInvalidPayload)
	}

	questions := make([]models.Question, 0, len(elements))

	for _, elem := range elements {
		var item rawPatchQuestion
		if err := DecodeStrictJSON(bytes.NewReader(elem), &item); err != nil {
			return nil, err
		}

		if item.Question == nil {
			return nil, fmt.Errorf("%w: question text is required", ErrInvalidPayload)
		}

		trimmed, err := validateTrimmedText(*item.Question)
		if err != nil {
			return nil, err
		}

		questions = append(questions, models.Question{
			Question: trimmed,
			Answer:   item.Answer,
		})
	}

	return questions, nil
}

// ApplicationHandler exposes HTTP endpoints for creating, reading, editing, and regenerating applications.
type ApplicationHandler struct {
	service ApplicationService
	logger  logger.Logger
}

// NewApplicationHandler constructs an ApplicationHandler with validated dependencies.
func NewApplicationHandler(service ApplicationService, logger logger.Logger) (*ApplicationHandler, error) {
	if service == nil {
		return nil, ErrNilService
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	return &ApplicationHandler{
		service: service,
		logger:  logger,
	}, nil
}

// RegisterRoutes mounts application endpoints onto router.
func (h *ApplicationHandler) RegisterRoutes(router *mux.Router) {
	router.HandleFunc("/api/matches/{id}/applications", h.CreateApplication).Methods(http.MethodPost)
	router.HandleFunc("/api/matches/{id}/applications", h.ListApplications).Methods(http.MethodGet)
	router.HandleFunc("/api/applications/{id}", h.GetApplication).Methods(http.MethodGet)
	router.HandleFunc("/api/applications/{id}", h.UpdateApplication).Methods(http.MethodPatch)
	router.HandleFunc("/api/applications/{id}/generation", h.RegenerateApplication).Methods(http.MethodPost)
}

// CreateApplication generates and saves a new application draft for a match.
func (h *ApplicationHandler) CreateApplication(w http.ResponseWriter, r *http.Request) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return
	}

	req, err := decodeGenerationRequest(r.Body)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidBody)

		return
	}

	packet, err := h.service.CreateApplication(r.Context(), matchID, req)
	if err != nil {
		h.writeApplicationError(w, err, detailMatchNotFound, "failed to create application", "match_id", matchID)

		return
	}

	WriteJSONResponse(w, http.StatusCreated, ApplicationResponseFromDomain(*packet))
}

// ListApplications returns paginated application drafts saved for a match.
func (h *ApplicationHandler) ListApplications(w http.ResponseWriter, r *http.Request) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return
	}

	limit, offset, err := parsePagination(r.URL.Query())
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidPagination)

		return
	}

	packets, total, err := h.service.ListApplications(r.Context(), matchID, limit, offset)
	if err != nil {
		h.writeApplicationError(w, err, detailMatchNotFound, "failed to list applications", "match_id", matchID)

		return
	}

	items := make([]ApplicationResponse, len(packets))
	for i, packet := range packets {
		items[i] = ApplicationResponseFromDomain(packet)
	}

	WriteJSONResponse(w, http.StatusOK, ApplicationsResponse{
		Applications: items,
		Total:        total,
		Limit:        limit,
		Offset:       offset,
	})
}

// GetApplication returns a single persisted application draft by ID.
func (h *ApplicationHandler) GetApplication(w http.ResponseWriter, r *http.Request) {
	appID, err := parsePositiveIntParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidAppID)

		return
	}

	packet, err := h.service.GetApplication(r.Context(), appID)
	if err != nil {
		h.writeApplicationError(w, err, detailApplicationNotFound, "failed to get application", "application_id", appID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, ApplicationResponseFromDomain(*packet))
}

// UpdateApplication applies partial manual edits to an existing application draft.
func (h *ApplicationHandler) UpdateApplication(w http.ResponseWriter, r *http.Request) {
	appID, err := parsePositiveIntParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidAppID)

		return
	}

	update, err := decodeApplicationPatch(r.Body)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidBody)

		return
	}

	packet, err := h.service.UpdateApplication(r.Context(), appID, update)
	if err != nil {
		h.writeApplicationError(w, err, detailApplicationNotFound, "failed to update application", "application_id", appID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, ApplicationResponseFromDomain(*packet))
}

// RegenerateApplication regenerates selected sections of an existing application draft.
func (h *ApplicationHandler) RegenerateApplication(w http.ResponseWriter, r *http.Request) {
	appID, err := parsePositiveIntParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidAppID)

		return
	}

	req, err := decodeGenerationRequest(r.Body)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidBody)

		return
	}

	packet, err := h.service.RegenerateApplication(r.Context(), appID, req)
	if err != nil {
		h.writeApplicationError(w, err, detailApplicationNotFound, "failed to regenerate application", "application_id", appID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, ApplicationResponseFromDomain(*packet))
}

func (h *ApplicationHandler) writeApplicationError(
	w http.ResponseWriter, err error, notFoundDetail, logMsg string, kv ...any,
) {
	switch {
	case errors.Is(err, services.ErrMatchNotFound), errors.Is(err, services.ErrApplicationNotFound):
		WriteErrorResponse(w, http.StatusNotFound, notFoundDetail)
	case errors.Is(err, services.ErrApplicationGenerationFailed):
		WriteErrorResponse(w, http.StatusBadGateway, detailAppGenFailed)
	default:
		writeInternalError(w, h.logger, logMsg, err, kv...)
	}
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
