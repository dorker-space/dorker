package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"
	"dorker/internal/services"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// MatchService defines domain operations consumed by MatchHandler.
type MatchService interface {
	ListMatches(ctx context.Context, tiers []models.SuitabilityTier, statuses []models.PipelineStatus, limit, offset int) ([]models.MatchedJob, int, error)
	ListApplicationMatches(ctx context.Context, tiers []models.SuitabilityTier, statuses []models.PipelineStatus, limit, offset int) ([]models.MatchedJob, int, error)
	GetMatchByID(ctx context.Context, matchID uuid.UUID) (*models.MatchedJob, error)
	GetMatchByJobID(ctx context.Context, jobID string) (*models.MatchedJob, error)
	GetCounts(ctx context.Context, statuses []models.PipelineStatus) (models.MatchCounts, error)
	GetDebug(ctx context.Context, matchID uuid.UUID) (*string, error)
	Report(ctx context.Context, matchID uuid.UUID, text string) error
	UpdatePipelineStatus(ctx context.Context, matchID uuid.UUID, status models.PipelineStatus) error
}

// MatchAnalyticsResponse serializes summary, pros, and cons paragraphs for a match.
type MatchAnalyticsResponse struct {
	Summary string   `json:"summary"`
	Pros    []string `json:"pros"`
	Cons    []string `json:"cons"`
}

// MatchResponse serializes a match using the HTTP contract shape.
type MatchResponse struct {
	ID                       uuid.UUID               `json:"id"`
	JobID                    string                  `json:"job_id"`
	SuitabilityTier          models.SuitabilityTier  `json:"suitability_tier"`
	PipelineStatus           models.PipelineStatus   `json:"pipeline_status"`
	TechnicalCapabilityScore float64                 `json:"technical_capability_score"`
	StrategicValueScore      float64                 `json:"strategic_value_score"`
	Analytics                *MatchAnalyticsResponse `json:"analytics"`
	RejectionReason          *string                 `json:"rejection_reason"`
	CreatedAt                *time.Time              `json:"created_at"`
	UpdatedAt                *time.Time              `json:"updated_at"`
}

// MatchesResponse serializes a paginated list of matches.
type MatchesResponse struct {
	Matches []MatchResponse `json:"matches"`
	Total   int             `json:"total"`
	Limit   int             `json:"limit"`
	Offset  int             `json:"offset"`
}

// MatchCountsResponse serializes per-tier match counts using uppercase tier keys.
type MatchCountsResponse struct {
	Suitable int `json:"SUITABLE"`
	Runway   int `json:"RUNWAY"`
	Stretch  int `json:"STRETCH"`
	Rejected int `json:"REJECTED"`
}

// MatchDebugResponse serializes the optional raw Jev debug payload.
type MatchDebugResponse struct {
	Debug *string `json:"debug"`
}

// MatchReportRequest represents the JSON body for submitting feedback on a match.
type MatchReportRequest struct {
	Text string `json:"text"`
}

// MatchStatusRequest represents the JSON body and response for updating pipeline status.
type MatchStatusRequest struct {
	Status models.PipelineStatus `json:"status"`
}

// MatchResponseFromDomain converts a domain MatchedJob into an HTTP MatchResponse DTO.
func MatchResponseFromDomain(match models.MatchedJob) MatchResponse {
	var analytics *MatchAnalyticsResponse
	if match.JobSummary != nil {
		analytics = &MatchAnalyticsResponse{
			Summary: match.JobSummary.Summary,
			Pros:    match.JobSummary.ProsParagraphs(),
			Cons:    match.JobSummary.ConsParagraphs(),
		}
	}

	return MatchResponse{
		ID:                       match.ID,
		JobID:                    match.JobID,
		SuitabilityTier:          match.SuitabilityTier,
		PipelineStatus:           match.PipelineStatus,
		TechnicalCapabilityScore: match.TechnicalCapabilityScore,
		StrategicValueScore:      match.StrategicValueScore,
		Analytics:                analytics,
		RejectionReason:          match.RejectionReason,
		CreatedAt:                match.CreatedAt,
		UpdatedAt:                match.UpdatedAt,
	}
}

// MatchHandler exposes HTTP endpoints for querying matches, counts, debug payloads, and updates.
type MatchHandler struct {
	service MatchService
	logger  logger.Logger
}

// NewMatchHandler constructs a MatchHandler with validated dependencies.
func NewMatchHandler(service MatchService, logger logger.Logger) (*MatchHandler, error) {
	if service == nil {
		return nil, ErrNilService
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	return &MatchHandler{
		service: service,
		logger:  logger,
	}, nil
}

// RegisterRoutes mounts match endpoints onto router, registering static subpaths before /{id}.
func (h *MatchHandler) RegisterRoutes(router *mux.Router) {
	router.HandleFunc("/api/matches", h.ListMatches).Methods(http.MethodGet)
	router.HandleFunc("/api/matches/applications", h.ListApplicationMatches).Methods(http.MethodGet)
	router.HandleFunc("/api/matches/counts", h.GetCounts).Methods(http.MethodGet)
	router.HandleFunc("/api/matches/by-job/{job_id}", h.GetMatchByJobID).Methods(http.MethodGet)
	router.HandleFunc("/api/matches/{id}", h.GetMatchByID).Methods(http.MethodGet)
	router.HandleFunc("/api/matches/{id}/debug", h.GetDebug).Methods(http.MethodGet)
	router.HandleFunc("/api/matches/{id}/reports", h.PostReport).Methods(http.MethodPost)
	router.HandleFunc("/api/matches/{id}/status", h.UpdateStatus).Methods(http.MethodPatch)
}

// ListMatches returns paginated matches filtered by optional tiers and pipeline_status values.
func (h *MatchHandler) ListMatches(w http.ResponseWriter, r *http.Request) {
	h.handleListMatches(w, r, h.service.ListMatches, "failed to list matches")
}

// ListApplicationMatches returns paginated matches eligible for or holding application drafts.
func (h *MatchHandler) ListApplicationMatches(w http.ResponseWriter, r *http.Request) {
	h.handleListMatches(w, r, h.service.ListApplicationMatches, "failed to list application matches")
}

type matchListFunc func(
	ctx context.Context, tiers []models.SuitabilityTier, statuses []models.PipelineStatus, limit, offset int,
) ([]models.MatchedJob, int, error)

func (h *MatchHandler) handleListMatches(
	w http.ResponseWriter, r *http.Request, listFn matchListFunc, logMsg string,
) {
	limit, offset, tiers, statuses, err := parseMatchListQuery(r.URL.Query())
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, err.Error())

		return
	}

	matches, total, err := listFn(r.Context(), tiers, statuses, limit, offset)
	if err != nil {
		writeInternalError(w, h.logger, logMsg, err, "limit", limit, "offset", offset)

		return
	}

	items := make([]MatchResponse, len(matches))
	for i, match := range matches {
		items[i] = MatchResponseFromDomain(match)
	}

	WriteJSONResponse(w, http.StatusOK, MatchesResponse{
		Matches: items,
		Total:   total,
		Limit:   limit,
		Offset:  offset,
	})
}

// GetCounts returns per-tier counts across optional pipeline statuses.
func (h *MatchHandler) GetCounts(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	for key := range query {
		if key != "pipeline_status" {
			WriteErrorResponse(w, http.StatusUnprocessableEntity, "Invalid query parameter.")

			return
		}
	}

	statuses, err := parsePipelineStatuses(query["pipeline_status"])
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, err.Error())

		return
	}

	counts, err := h.service.GetCounts(r.Context(), statuses)
	if err != nil {
		writeInternalError(w, h.logger, "failed to get match counts", err)

		return
	}

	WriteJSONResponse(w, http.StatusOK, MatchCountsResponse{
		Suitable: counts.Suitable,
		Runway:   counts.Runway,
		Stretch:  counts.Stretch,
		Rejected: counts.Rejected,
	})
}

// GetMatchByJobID returns the latest match associated with a job ID.
func (h *MatchHandler) GetMatchByJobID(w http.ResponseWriter, r *http.Request) {
	jobID := mux.Vars(r)["job_id"]
	if jobID == "" {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, "Invalid job id.")

		return
	}

	match, err := h.service.GetMatchByJobID(r.Context(), jobID)
	if err != nil {
		h.writeMatchLookupError(w, err, "failed to get match by job id", "job_id", jobID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, MatchResponseFromDomain(*match))
}

// GetMatchByID returns a single match by UUID.
func (h *MatchHandler) GetMatchByID(w http.ResponseWriter, r *http.Request) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return
	}

	match, err := h.service.GetMatchByID(r.Context(), matchID)
	if err != nil {
		h.writeMatchLookupError(w, err, "failed to get match", "match_id", matchID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, MatchResponseFromDomain(*match))
}

// GetDebug returns the raw debug JSON payload stored for a match.
func (h *MatchHandler) GetDebug(w http.ResponseWriter, r *http.Request) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return
	}

	debugPayload, err := h.service.GetDebug(r.Context(), matchID)
	if err != nil {
		h.writeMatchLookupError(w, err, "failed to get match debug", "match_id", matchID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, MatchDebugResponse{Debug: debugPayload})
}

// PostReport submits feedback text for a match and returns 204 No Content.
func (h *MatchHandler) PostReport(w http.ResponseWriter, r *http.Request) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return
	}

	var req MatchReportRequest
	if err := DecodeStrictJSON(r.Body, &req); err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidBody)

		return
	}

	trimmed, err := validateTrimmedText(req.Text)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, err.Error())

		return
	}

	if err := h.service.Report(r.Context(), matchID, trimmed); err != nil {
		if errors.Is(err, services.ErrInvalidReportMessage) {
			WriteErrorResponse(w, http.StatusUnprocessableEntity, err.Error())

			return
		}

		h.writeMatchLookupError(w, err, "failed to save match report", "match_id", matchID)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// UpdateStatus transitions the pipeline status of a match.
func (h *MatchHandler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return
	}

	var req MatchStatusRequest
	if err := DecodeStrictJSON(r.Body, &req); err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidBody)

		return
	}

	if !isValidPipelineStatus(req.Status) {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, "Invalid pipeline status.")

		return
	}

	if err := h.service.UpdatePipelineStatus(r.Context(), matchID, req.Status); err != nil {
		h.writeMatchLookupError(w, err, "failed to update pipeline status", "match_id", matchID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, req)
}

func (h *MatchHandler) writeMatchLookupError(
	w http.ResponseWriter, err error, logMsg string, kv ...any,
) {
	if errors.Is(err, services.ErrMatchNotFound) {
		WriteErrorResponse(w, http.StatusNotFound, detailMatchNotFound)

		return
	}

	writeInternalError(w, h.logger, logMsg, err, kv...)
}

func parseMatchListQuery(
	query url.Values,
) (int, int, []models.SuitabilityTier, []models.PipelineStatus, error) {
	limit, offset, err := parsePagination(query, "tiers", "pipeline_status")
	if err != nil {
		return 0, 0, nil, nil, err
	}

	tiers, err := parseSuitabilityTiers(query["tiers"])
	if err != nil {
		return 0, 0, nil, nil, err
	}

	statuses, err := parsePipelineStatuses(query["pipeline_status"])
	if err != nil {
		return 0, 0, nil, nil, err
	}

	return limit, offset, tiers, statuses, nil
}

func parseSuitabilityTiers(raw []string) ([]models.SuitabilityTier, error) {
	if raw == nil {
		return nil, nil
	}

	tiers := make([]models.SuitabilityTier, 0, len(raw))

	for _, item := range raw {
		tier := models.SuitabilityTier(item)
		switch tier {
		case models.Suitable, models.Runway, models.Stretch, models.Rejected:
			tiers = append(tiers, tier)
		default:
			return nil, fmt.Errorf("%w: invalid suitability tier %q", ErrInvalidQueryParams, item)
		}
	}

	return tiers, nil
}

func parsePipelineStatuses(raw []string) ([]models.PipelineStatus, error) {
	if raw == nil {
		return nil, nil
	}

	statuses := make([]models.PipelineStatus, 0, len(raw))

	for _, item := range raw {
		status := models.PipelineStatus(item)
		if !isValidPipelineStatus(status) {
			return nil, fmt.Errorf("%w: invalid pipeline status %q", ErrInvalidQueryParams, item)
		}

		statuses = append(statuses, status)
	}

	return statuses, nil
}

func isValidPipelineStatus(status models.PipelineStatus) bool {
	switch status {
	case models.Pending, models.Applied, models.Ghosted, models.Interviewing,
		models.RejectedEarly, models.RejectedLate, models.Declined,
		models.Offer, models.Ignored, models.Skipped:
		return true
	default:
		return false
	}
}
