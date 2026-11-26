package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"dorker/internal/services"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const (
	defaultPageLimit  = 50
	maxPageLimit      = 250
	maxTextRunes      = 16000
	maxJSONBodyBytes  = 10 << 20
	detailNotFound    = "Not found."
	detailMethodError = "Method not allowed."

	detailRequestFailed       = "Request failed. Check server logs."
	detailInvalidBody         = "Malformed or invalid request body."
	detailInvalidPagination   = "Invalid pagination parameters."
	detailInvalidMatchID      = "Invalid match ID."
	detailInvalidAppID        = "Invalid application ID."
	detailMatchNotFound       = "Match not found."
	detailJobNotFound         = "Job not found."
	detailApplicationNotFound = "Application not found."
	detailReplyFailed         = "Reply failed. Reload the discussion before retrying."
)

// Constructor and decoding sentinel errors.
var (
	ErrNilLogger          = errors.New("logger cannot be nil")
	ErrNilService         = errors.New("service cannot be nil")
	ErrInvalidPayload     = errors.New("invalid request payload")
	ErrInvalidQueryParams = errors.New("invalid query parameters")
)

// Logger defines structured logging required by HTTP handlers and middleware.
type Logger interface {
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
	Debug(msg string, args ...any)
}

// ErrorResponse represents the standard HTTP JSON error payload.
type ErrorResponse struct {
	Detail string `json:"detail"`
}

// DiscussionReplyErrorResponse represents a reply failure payload indicating persistence state.
type DiscussionReplyErrorResponse struct {
	Detail string `json:"detail"`
	Saved  bool   `json:"saved"`
}

// WriteJSONResponse encodes payload as JSON and writes it with the specified HTTP status code.
func WriteJSONResponse(w http.ResponseWriter, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		body = []byte(`{"detail":"` + detailRequestFailed + `"}`)
		status = http.StatusInternalServerError
	}

	body = append(body, '\n')

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	_, _ = w.Write(body)
}

// WriteErrorResponse writes a standard JSON error envelope with detail.
func WriteErrorResponse(w http.ResponseWriter, status int, detail string) {
	WriteJSONResponse(w, status, ErrorResponse{Detail: detail})
}

func writeInternalError(w http.ResponseWriter, logger Logger, logMsg string, err error, kv ...any) {
	args := append([]any{"error", err}, kv...)
	logger.Error(logMsg, args...)
	WriteErrorResponse(w, http.StatusInternalServerError, detailRequestFailed)
}

// DecodeStrictJSON decodes a single non-null JSON value from r while rejecting unknown fields and trailing data.
func DecodeStrictJSON(r io.Reader, dst any) error {
	if r == nil {
		return fmt.Errorf("%w: empty body", ErrInvalidPayload)
	}

	raw, err := io.ReadAll(io.LimitReader(r, maxJSONBodyBytes+1))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidPayload, err)
	}

	if len(raw) > maxJSONBodyBytes {
		return fmt.Errorf("%w: body exceeds size limit", ErrInvalidPayload)
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("%w: request body must be a JSON value", ErrInvalidPayload)
	}

	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidPayload, err)
	}

	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: unexpected trailing data", ErrInvalidPayload)
	}

	return nil
}

func parsePagination(query url.Values, allowedKeys ...string) (int, int, error) {
	for key := range query {
		if key != "limit" && key != "offset" && !slices.Contains(allowedKeys, key) {
			return 0, 0, fmt.Errorf("%w: unknown query parameter %q", ErrInvalidQueryParams, key)
		}
	}

	limit := defaultPageLimit

	if rawVals, ok := query["limit"]; ok {
		if len(rawVals) != 1 {
			return 0, 0, fmt.Errorf("%w: duplicate limit", ErrInvalidQueryParams)
		}

		parsed, err := strconv.Atoi(rawVals[0])
		if err != nil || parsed < 1 || parsed > maxPageLimit {
			return 0, 0, fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalidQueryParams, maxPageLimit)
		}

		limit = parsed
	}

	offset := 0

	if rawVals, ok := query["offset"]; ok {
		if len(rawVals) != 1 {
			return 0, 0, fmt.Errorf("%w: duplicate offset", ErrInvalidQueryParams)
		}

		parsed, err := strconv.Atoi(rawVals[0])
		if err != nil || parsed < 0 {
			return 0, 0, fmt.Errorf("%w: offset must be non-negative", ErrInvalidQueryParams)
		}

		offset = parsed
	}

	return limit, offset, nil
}

func parseUUIDParam(r *http.Request) (uuid.UUID, error) {
	raw := mux.Vars(r)["id"]

	parsed, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: invalid UUID %q", ErrInvalidQueryParams, raw)
	}

	return parsed, nil
}

func parsePositiveIntParam(r *http.Request) (int, error) {
	raw := mux.Vars(r)["id"]

	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 1 {
		return 0, fmt.Errorf("%w: invalid positive integer %q", ErrInvalidQueryParams, raw)
	}

	return parsed, nil
}

func validateTrimmedText(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	count := utf8.RuneCountInString(trimmed)

	if count < 1 || count > maxTextRunes {
		return "", fmt.Errorf("%w: text must be between 1 and %d characters", ErrInvalidPayload, maxTextRunes)
	}

	return trimmed, nil
}

func stripErrorPrefix(err, sentinel error) string {
	msg := err.Error()
	prefix := sentinel.Error() + ": "

	if trimmed, ok := strings.CutPrefix(msg, prefix); ok && trimmed != "" {
		return trimmed
	}

	return msg
}

func isServiceConflict(err error) bool {
	return errors.Is(err, services.ErrDiscussionConflict)
}
