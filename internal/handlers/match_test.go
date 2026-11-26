package handlers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dorker/internal/handlers"
	"dorker/internal/handlers/mocks"
	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/services"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestMatchHandlerConstructorValidation(t *testing.T) {
	svc := mocks.NewMockMatchService(t)
	logger := logmocks.NewMockLogger(t)

	_, err := handlers.NewMatchHandler(nil, logger)
	require.ErrorIs(t, err, handlers.ErrNilService)

	_, err = handlers.NewMatchHandler(svc, nil)
	require.ErrorIs(t, err, handlers.ErrNilLogger)
}

func TestMatchHandlerListCountsAndLookupRoutes(t *testing.T) {
	svc := mocks.NewMockMatchService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewMatchHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	matchID := uuid.New()
	created := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	match := models.MatchedJob{
		ID:                       matchID,
		JobID:                    "synthetic:job",
		SuitabilityTier:          models.Suitable,
		PipelineStatus:           models.Pending,
		TechnicalCapabilityScore: 0.8,
		StrategicValueScore:      0.9,
		JobSummary:               &models.JobAnalytics{Summary: "Summary", Pros: "One\n\nTwo", Cons: ""},
		CreatedAt:                &created,
	}

	svc.EXPECT().ListMatches(
		mock.Anything,
		[]models.SuitabilityTier{models.Suitable, models.Rejected},
		[]models.PipelineStatus{models.Pending, models.Offer},
		25,
		10,
	).Return([]models.MatchedJob{match}, 123, nil).Once()

	listRec := httptest.NewRecorder()
	listReq := httptest.NewRequestWithContext(t.Context(),
		http.MethodGet,
		"/api/matches?limit=25&offset=10&tiers=SUITABLE&tiers=REJECTED&pipeline_status=PENDING&pipeline_status=OFFER",
		nil,
	)
	router.ServeHTTP(listRec, listReq)
	require.Equal(t, http.StatusOK, listRec.Code)

	var listBody map[string]any
	require.NoError(t, json.Unmarshal(listRec.Body.Bytes(), &listBody))
	assert.Equal(t, float64(123), listBody["total"])

	svc.EXPECT().ListApplicationMatches(mock.Anything, ([]models.SuitabilityTier)(nil), ([]models.PipelineStatus)(nil), 50, 0).
		Return([]models.MatchedJob{match}, 42, nil).Once()

	appMatchesRec := httptest.NewRecorder()
	router.ServeHTTP(appMatchesRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/applications", nil))
	require.Equal(t, http.StatusOK, appMatchesRec.Code)

	svc.EXPECT().GetCounts(mock.Anything, []models.PipelineStatus{models.Applied}).
		Return(models.MatchCounts{Suitable: 5, Runway: 1}, nil).Once()

	countsRec := httptest.NewRecorder()
	router.ServeHTTP(countsRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/counts?pipeline_status=APPLIED", nil))
	require.Equal(t, http.StatusOK, countsRec.Code)
	assert.JSONEq(t, `{"SUITABLE":5,"RUNWAY":1,"STRETCH":0,"REJECTED":0}`, countsRec.Body.String())

	svc.EXPECT().GetMatchByJobID(mock.Anything, "synthetic:job").Return(&match, nil).Once()

	byJobRec := httptest.NewRecorder()
	router.ServeHTTP(byJobRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/by-job/synthetic:job", nil))
	require.Equal(t, http.StatusOK, byJobRec.Code)

	svc.EXPECT().GetMatchByID(mock.Anything, matchID).Return(&match, nil).Once()

	detailRec := httptest.NewRecorder()
	router.ServeHTTP(detailRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/"+matchID.String(), nil))
	require.Equal(t, http.StatusOK, detailRec.Code)

	var detail map[string]any
	require.NoError(t, json.Unmarshal(detailRec.Body.Bytes(), &detail))
	assert.Contains(t, detail, "updated_at")
	assert.Nil(t, detail["updated_at"])
}

func TestMatchHandlerDebugReportStatusAndErrors(t *testing.T) {
	svc := mocks.NewMockMatchService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewMatchHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	matchID := uuid.New()
	debugJSON := `{"synthetic":true}`
	svc.EXPECT().GetDebug(mock.Anything, matchID).Return(&debugJSON, nil).Once()

	debugRec := httptest.NewRecorder()
	router.ServeHTTP(debugRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/"+matchID.String()+"/debug", nil))
	require.Equal(t, http.StatusOK, debugRec.Code)
	assert.JSONEq(t, `{"debug":"{\"synthetic\":true}"}`, debugRec.Body.String())

	svc.EXPECT().Report(mock.Anything, matchID, "Synthetic report").Return(nil).Once()

	reportRec := httptest.NewRecorder()
	router.ServeHTTP(reportRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/matches/"+matchID.String()+"/reports", bytes.NewBufferString(`{"text":"  Synthetic report  "}`)))
	assert.Equal(t, http.StatusNoContent, reportRec.Code)
	assert.Empty(t, reportRec.Body.Bytes())

	svc.EXPECT().UpdatePipelineStatus(mock.Anything, matchID, models.Applied).Return(nil).Once()

	statusRec := httptest.NewRecorder()
	router.ServeHTTP(statusRec, httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/matches/"+matchID.String()+"/status", bytes.NewBufferString(`{"status":"APPLIED"}`)))
	require.Equal(t, http.StatusOK, statusRec.Code)
	assert.JSONEq(t, `{"status":"APPLIED"}`, statusRec.Body.String())

	// Validation rejections (invalid UUID, blank/oversize report, invalid status, unknown filter).
	for _, req := range []*http.Request{
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/not-a-uuid", nil),
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches?tiers=UNKNOWN", nil),
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/counts?pipeline_status=BOGUS", nil),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/matches/"+matchID.String()+"/reports", bytes.NewBufferString(`{"text":"   "}`)),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/matches/"+matchID.String()+"/reports", bytes.NewBufferString(`{"text":"`+strings.Repeat("x", 16001)+`"}`)),
		httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/matches/"+matchID.String()+"/status", bytes.NewBufferString(`{"status":"BOGUS"}`)),
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	}

	// Not found and internal error mapping.
	svc.EXPECT().GetMatchByID(mock.Anything, matchID).Return(nil, services.ErrMatchNotFound).Once()

	missingRec := httptest.NewRecorder()
	router.ServeHTTP(missingRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/"+matchID.String(), nil))
	assert.Equal(t, http.StatusNotFound, missingRec.Code)

	svc.EXPECT().Report(mock.Anything, matchID, "ok").Return(errors.New("db write error")).Once()
	logger.EXPECT().Error("failed to save match report", mock.Anything).Once()

	errRec := httptest.NewRecorder()
	router.ServeHTTP(errRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/matches/"+matchID.String()+"/reports", bytes.NewBufferString(`{"text":"ok"}`)))
	assert.Equal(t, http.StatusInternalServerError, errRec.Code)
}
