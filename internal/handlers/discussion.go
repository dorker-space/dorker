package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"
	"dorker/internal/services"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const streamEventError = "error"

// DiscussionService defines domain operations consumed by DiscussionHandler.
type DiscussionService interface {
	GetDiscussion(ctx context.Context, matchID uuid.UUID) (*models.Discussion, error)
	Start(ctx context.Context, matchID uuid.UUID) error
	SendMessage(ctx context.Context, matchID uuid.UUID, text string) (*models.DiscussionReply, error)
	StreamMessage(ctx context.Context, matchID uuid.UUID, text string) (services.DiscussionReplyStream, error)
	Finish(ctx context.Context, matchID uuid.UUID) error
}

// DiscussionMessageRequest represents the JSON body for sending or streaming a message.
type DiscussionMessageRequest struct {
	Text string `json:"text"`
}

// DiscussionMessageResponse exposes only user-visible discussion message fields.
type DiscussionMessageResponse struct {
	ID        uuid.UUID             `json:"id"`
	Role      models.DiscussionRole `json:"role"`
	Content   string                `json:"content"`
	CreatedAt time.Time             `json:"created_at"`
}

// DiscussionResponse serializes the discussion lifecycle state and visible message history.
type DiscussionResponse struct {
	State    models.DiscussionState      `json:"state"`
	Messages []DiscussionMessageResponse `json:"messages"`
}

// DiscussionReplyResponse serializes both persisted messages produced by a synchronous turn.
type DiscussionReplyResponse struct {
	UserMessage      DiscussionMessageResponse `json:"user_message"`
	AssistantMessage DiscussionMessageResponse `json:"assistant_message"`
}

// DiscussionStreamMessageEvent represents an "accepted" or "done" NDJSON event.
type DiscussionStreamMessageEvent struct {
	Type    models.DiscussionEventType `json:"type"`
	Message DiscussionMessageResponse  `json:"message"`
}

// DiscussionStreamDeltaEvent represents a streamed text delta NDJSON event.
type DiscussionStreamDeltaEvent struct {
	Type models.DiscussionEventType `json:"type"`
	Text string                     `json:"text"`
}

// DiscussionStreamErrorEvent represents a terminal NDJSON stream error event.
type DiscussionStreamErrorEvent struct {
	Type   string `json:"type"`
	Detail string `json:"detail"`
	Saved  bool   `json:"saved"`
}

// DiscussionMessageResponseFromDomain converts a domain DiscussionMessage into a client-safe DTO.
func DiscussionMessageResponseFromDomain(msg models.DiscussionMessage) DiscussionMessageResponse {
	return DiscussionMessageResponse{
		ID:        msg.ID,
		Role:      msg.Role,
		Content:   msg.Content,
		CreatedAt: msg.CreatedAt,
	}
}

// DiscussionHandler exposes HTTP endpoints for per-match discussions and NDJSON streaming.
type DiscussionHandler struct {
	service DiscussionService
	logger  logger.Logger
}

// NewDiscussionHandler constructs a DiscussionHandler with validated dependencies.
func NewDiscussionHandler(service DiscussionService, logger logger.Logger) (*DiscussionHandler, error) {
	if service == nil {
		return nil, ErrNilService
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	return &DiscussionHandler{
		service: service,
		logger:  logger,
	}, nil
}

// RegisterRoutes mounts discussion lifecycle and messaging routes onto router.
func (h *DiscussionHandler) RegisterRoutes(router *mux.Router) {
	router.HandleFunc("/api/matches/{id}/discussion", h.GetDiscussion).Methods(http.MethodGet)
	router.HandleFunc("/api/matches/{id}/discussion/start", h.Start).Methods(http.MethodPost)
	router.HandleFunc("/api/matches/{id}/discussion/messages", h.SendMessage).Methods(http.MethodPost)
	router.HandleFunc("/api/matches/{id}/discussion/stream", h.StreamMessage).Methods(http.MethodPost)
	router.HandleFunc("/api/matches/{id}/discussion/finish", h.Finish).Methods(http.MethodPost)
}

// GetDiscussion returns discussion state and visible message history for a match.
func (h *DiscussionHandler) GetDiscussion(w http.ResponseWriter, r *http.Request) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return
	}

	discussion, err := h.service.GetDiscussion(r.Context(), matchID)
	if err != nil {
		h.writeDiscussionError(w, err, "failed to load discussion", matchID)

		return
	}

	messages := make([]DiscussionMessageResponse, len(discussion.Messages))
	for i, msg := range discussion.Messages {
		messages[i] = DiscussionMessageResponseFromDomain(msg)
	}

	WriteJSONResponse(w, http.StatusOK, DiscussionResponse{
		State:    discussion.State,
		Messages: messages,
	})
}

// Start initializes a discussion context for a match.
func (h *DiscussionHandler) Start(w http.ResponseWriter, r *http.Request) {
	h.handleLifecycle(w, r, h.service.Start, "failed to start discussion")
}

// Finish marks an open discussion as finished.
func (h *DiscussionHandler) Finish(w http.ResponseWriter, r *http.Request) {
	h.handleLifecycle(w, r, h.service.Finish, "failed to finish discussion")
}

func (h *DiscussionHandler) handleLifecycle(
	w http.ResponseWriter,
	r *http.Request,
	action func(context.Context, uuid.UUID) error,
	logMsg string,
) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return
	}

	if err := action(r.Context(), matchID); err != nil {
		h.writeDiscussionError(w, err, logMsg, matchID)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// SendMessage posts one user message and returns the synchronously persisted reply pair.
func (h *DiscussionHandler) SendMessage(w http.ResponseWriter, r *http.Request) {
	matchID, text, ok := h.parseMessageRequest(w, r)
	if !ok {
		return
	}

	reply, err := h.service.SendMessage(r.Context(), matchID, text)
	if err != nil {
		h.writeDiscussionError(w, err, "failed to send discussion message", matchID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, DiscussionReplyResponse{
		UserMessage:      DiscussionMessageResponseFromDomain(reply.UserMessage),
		AssistantMessage: DiscussionMessageResponseFromDomain(reply.AssistantMessage),
	})
}

// StreamMessage opens an NDJSON response stream emitting accepted, delta, done, or error events.
func (h *DiscussionHandler) StreamMessage(w http.ResponseWriter, r *http.Request) {
	matchID, text, ok := h.parseMessageRequest(w, r)
	if !ok {
		return
	}

	stream, err := h.service.StreamMessage(r.Context(), matchID, text)
	if err != nil {
		h.writeDiscussionError(w, err, "failed to start discussion stream", matchID)

		return
	}

	defer func() {
		if closeErr := stream.Close(); closeErr != nil {
			h.logger.Warn("failed to close discussion stream", "match_id", matchID, "error", closeErr)
		}
	}()

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	h.writeStreamEvents(w, stream, matchID)
}

func (h *DiscussionHandler) writeStreamEvents(
	w http.ResponseWriter, stream services.DiscussionReplyStream, matchID uuid.UUID,
) {
	flusher, canFlush := w.(http.Flusher)
	saved := false

	for {
		event, ok := stream.Next()
		if !ok {
			break
		}

		payload, accepted := encodeStreamEvent(event)
		if accepted {
			saved = true
		}

		if payload != nil {
			writeNDJSONLine(w, payload)

			if canFlush {
				flusher.Flush()
			}
		}
	}

	if err := stream.Err(); err != nil {
		errEvent := h.streamErrorEvent(err, saved, matchID)
		writeNDJSONLine(w, errEvent)

		if canFlush {
			flusher.Flush()
		}
	}
}

func encodeStreamEvent(event models.DiscussionStreamEvent) (any, bool) {
	switch event.Type {
	case models.DiscussionEventAccepted:
		if event.Message == nil {
			return nil, true
		}

		return DiscussionStreamMessageEvent{
			Type:    models.DiscussionEventAccepted,
			Message: DiscussionMessageResponseFromDomain(*event.Message),
		}, true
	case models.DiscussionEventDelta:
		return DiscussionStreamDeltaEvent{
			Type: models.DiscussionEventDelta,
			Text: event.Text,
		}, false
	case models.DiscussionEventDone:
		if event.Message == nil {
			return nil, false
		}

		return DiscussionStreamMessageEvent{
			Type:    models.DiscussionEventDone,
			Message: DiscussionMessageResponseFromDomain(*event.Message),
		}, false
	default:
		return nil, false
	}
}

func (h *DiscussionHandler) streamErrorEvent(
	err error, saved bool, matchID uuid.UUID,
) DiscussionStreamErrorEvent {
	var replyErr *services.DiscussionReplyError
	if errors.As(err, &replyErr) {
		return DiscussionStreamErrorEvent{
			Type:   streamEventError,
			Detail: detailReplyFailed,
			Saved:  saved || replyErr.Saved,
		}
	}

	if isServiceConflict(err) {
		return DiscussionStreamErrorEvent{
			Type:   streamEventError,
			Detail: stripErrorPrefix(err, services.ErrDiscussionConflict),
			Saved:  saved,
		}
	}

	if errors.Is(err, services.ErrMatchNotFound) {
		return DiscussionStreamErrorEvent{
			Type:   streamEventError,
			Detail: detailMatchNotFound,
			Saved:  saved,
		}
	}

	h.logger.Error("discussion stream failed", "match_id", matchID, "error", err)

	return DiscussionStreamErrorEvent{
		Type:   streamEventError,
		Detail: detailReplyFailed,
		Saved:  saved,
	}
}

func writeNDJSONLine(w io.Writer, payload any) {
	line, err := json.Marshal(payload)
	if err != nil {
		return
	}

	line = append(line, '\n')
	_, _ = w.Write(line)
}

func (h *DiscussionHandler) parseMessageRequest(
	w http.ResponseWriter, r *http.Request,
) (uuid.UUID, string, bool) {
	matchID, err := parseUUIDParam(r)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidMatchID)

		return uuid.Nil, "", false
	}

	var req DiscussionMessageRequest
	if err := DecodeStrictJSON(r.Body, &req); err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidBody)

		return uuid.Nil, "", false
	}

	trimmed, err := validateTrimmedText(req.Text)
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, err.Error())

		return uuid.Nil, "", false
	}

	return matchID, trimmed, true
}

func (h *DiscussionHandler) writeDiscussionError(
	w http.ResponseWriter, err error, logMsg string, matchID uuid.UUID,
) {
	if errors.Is(err, services.ErrMatchNotFound) {
		WriteErrorResponse(w, http.StatusNotFound, detailMatchNotFound)

		return
	}

	if isServiceConflict(err) {
		WriteErrorResponse(w, http.StatusConflict, stripErrorPrefix(err, services.ErrDiscussionConflict))

		return
	}

	var replyErr *services.DiscussionReplyError
	if errors.As(err, &replyErr) {
		WriteJSONResponse(w, http.StatusBadGateway, DiscussionReplyErrorResponse{
			Detail: detailReplyFailed,
			Saved:  replyErr.Saved,
		})

		return
	}

	if errors.Is(err, services.ErrInvalidDiscussionMessage) {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, err.Error())

		return
	}

	writeInternalError(w, h.logger, logMsg, err, "match_id", matchID)
}
