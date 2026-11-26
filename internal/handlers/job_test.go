package handlers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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

func strPtr(v string) *string {
	return &v
}

func TestJobHandlerConstructorValidation(t *testing.T) {
	svc := mocks.NewMockJobService(t)
	logger := logmocks.NewMockLogger(t)

	_, err := handlers.NewJobHandler(nil, logger)
	require.ErrorIs(t, err, handlers.ErrNilService)

	_, err = handlers.NewJobHandler(svc, nil)
	require.ErrorIs(t, err, handlers.ErrNilLogger)
}

func TestJobHandlerListAndDetailContracts(t *testing.T) {
	svc := mocks.NewMockJobService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewJobHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	posted := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	job := models.Job{
		ID:          "synthetic:job-123",
		Title:       "Backend Engineer",
		Company:     &models.Company{ID: 7, Name: "Synthetic Company"},
		Description: "Synthetic job",
		URL:         strPtr("https://example.com/jobs/123"),
		ATS:         strPtr("custom"),
		Questions:   []string{"Why this role?"},
		PostedAt:    &posted,
	}

	svc.EXPECT().ListJobs(mock.Anything, 50, 0).Return([]models.Job{job}, 123, nil).Once()

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/jobs", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var listBody map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listBody))
	assert.Equal(t, float64(123), listBody["total"])
	assert.Equal(t, float64(50), listBody["limit"])
	assert.Equal(t, float64(0), listBody["offset"])

	svc.EXPECT().GetJobByID(mock.Anything, "synthetic:job-123").Return(&job, nil).Once()

	detailRec := httptest.NewRecorder()
	router.ServeHTTP(detailRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/jobs/synthetic:job-123", nil))
	require.Equal(t, http.StatusOK, detailRec.Code)

	var detail map[string]any
	require.NoError(t, json.Unmarshal(detailRec.Body.Bytes(), &detail))
	assert.Equal(t, "synthetic:job-123", detail["id"])
	assert.Equal(t, "Synthetic Company", detail["company"])
	assert.Equal(t, "custom", detail["ats_type"])
	assert.Equal(t, []any{"Why this role?"}, detail["questions"])

	// Invalid pagination queries must return 422 without invoking service.
	for _, query := range []string{"limit=0", "limit=251", "limit=no", "offset=-1", "extra=1"} {
		badRec := httptest.NewRecorder()
		router.ServeHTTP(badRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/jobs?"+query, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, badRec.Code)
	}

	// Missing job -> 404, unexpected error -> safe 500.
	svc.EXPECT().GetJobByID(mock.Anything, "missing").Return(nil, services.ErrJobNotFound).Once()

	missingRec := httptest.NewRecorder()
	router.ServeHTTP(missingRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/jobs/missing", nil))
	assert.Equal(t, http.StatusNotFound, missingRec.Code)
	assert.JSONEq(t, `{"detail":"Job not found."}`, missingRec.Body.String())

	svc.EXPECT().ListJobs(mock.Anything, 50, 0).Return(nil, 0, errors.New("private db detail")).Once()
	logger.EXPECT().Error("failed to list jobs", mock.Anything).Once()

	errRec := httptest.NewRecorder()
	router.ServeHTTP(errRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/jobs", nil))
	assert.Equal(t, http.StatusInternalServerError, errRec.Code)
	assert.JSONEq(t, `{"detail":"Request failed. Check server logs."}`, errRec.Body.String())
}

func TestJobHandlerScrapeEndpoint(t *testing.T) {
	svc := mocks.NewMockJobService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewJobHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	// Invalid bodies -> 422.
	for _, body := range []string{`{}`, `{"url":"ftp://example.com/job"}`, `{"url":"https://example.com","extra":1}`, `null`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/jobs/scrape", bytes.NewBufferString(body))
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	}

	// Successful scrape -> 201.
	matchID := uuid.New()
	created := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	svc.EXPECT().ScrapeJob(mock.Anything, "https://example.com/jobs/1").Return(
		&models.Job{ID: "job-1", Title: "Go Dev", Description: "Desc", URL: strPtr("https://example.com/jobs/1"), ATS: strPtr("custom")},
		&models.MatchedJob{ID: matchID, JobID: "job-1", SuitabilityTier: models.Suitable, PipelineStatus: models.Pending, CreatedAt: &created},
		nil,
	).Once()

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/jobs/scrape", bytes.NewBufferString(`{"url":"https://example.com/jobs/1"}`)))
	require.Equal(t, http.StatusCreated, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Contains(t, body, "job")
	assert.Contains(t, body, "match")

	// Unconfigured scraper -> 503.
	svc.EXPECT().ScrapeJob(mock.Anything, "https://example.com/jobs/2").Return(nil, nil, services.ErrJobScraperNotConfigured).Once()

	unconfRec := httptest.NewRecorder()
	router.ServeHTTP(unconfRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/jobs/scrape", bytes.NewBufferString(`{"url":"https://example.com/jobs/2"}`)))
	assert.Equal(t, http.StatusServiceUnavailable, unconfRec.Code)

	// Login wall and scrape error -> 502.
	svc.EXPECT().ScrapeJob(mock.Anything, "https://example.com/jobs/3").Return(nil, nil, &services.LoginWallError{Message: "Sign in required."}).Once()

	lwRec := httptest.NewRecorder()
	router.ServeHTTP(lwRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/jobs/scrape", bytes.NewBufferString(`{"url":"https://example.com/jobs/3"}`)))
	assert.Equal(t, http.StatusBadGateway, lwRec.Code)
	assert.JSONEq(t, `{"detail":"Sign in required."}`, lwRec.Body.String())

	svc.EXPECT().ScrapeJob(mock.Anything, "https://example.com/jobs/4").Return(nil, nil, services.ErrJobScrapeFailed).Once()

	failRec := httptest.NewRecorder()
	router.ServeHTTP(failRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/jobs/scrape", bytes.NewBufferString(`{"url":"https://example.com/jobs/4"}`)))
	assert.Equal(t, http.StatusBadGateway, failRec.Code)
}
