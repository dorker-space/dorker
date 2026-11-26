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

func TestApplicationHandlerConstructorValidation(t *testing.T) {
	svc := mocks.NewMockApplicationService(t)
	logger := logmocks.NewMockLogger(t)

	_, err := handlers.NewApplicationHandler(nil, logger)
	require.ErrorIs(t, err, handlers.ErrNilService)

	_, err = handlers.NewApplicationHandler(svc, nil)
	require.ErrorIs(t, err, handlers.ErrNilLogger)
}

func TestApplicationHandlerCRUDAndGenerationContracts(t *testing.T) {
	svc := mocks.NewMockApplicationService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewApplicationHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	matchID := uuid.New()
	created := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	draft := models.ApplicationPacket{
		ID:          7,
		JobID:       "synthetic:job",
		MatchID:     matchID,
		CoverLetter: strPtr("  Authored letter\n"),
		Questions:   []models.Question{{Question: "Why?"}},
		CreatedAt:   &created,
	}

	// Default generation flags (true, true) with trimmed questions.
	svc.EXPECT().CreateApplication(mock.Anything, matchID, models.ApplicationGenerationRequest{
		GenerateCoverLetter: true,
		GenerateAnswers:     true,
		Questions:           []string{"Why?"},
	}).Return(&draft, nil).Once()

	createRec := httptest.NewRecorder()
	router.ServeHTTP(createRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPost,
		"/api/matches/"+matchID.String()+"/applications",
		bytes.NewBufferString(`{"questions":["  Why?  "]}`),
	))
	require.Equal(t, http.StatusCreated, createRec.Code)

	var createdBody map[string]any
	require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &createdBody))
	assert.Equal(t, float64(7), createdBody["id"])
	assert.Contains(t, createdBody, "updated_at")
	assert.Nil(t, createdBody["updated_at"])

	svc.EXPECT().ListApplications(mock.Anything, matchID, 50, 0).Return([]models.ApplicationPacket{draft}, 1, nil).Once()

	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/"+matchID.String()+"/applications", nil))
	require.Equal(t, http.StatusOK, listRec.Code)

	svc.EXPECT().GetApplication(mock.Anything, 7).Return(&draft, nil).Once()

	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/applications/7", nil))
	require.Equal(t, http.StatusOK, getRec.Code)

	// Patch preserves untrimmed answer/cover letter while trimming question text and allowing explicit null cover_letter.
	svc.EXPECT().UpdateApplication(mock.Anything, 7, mock.MatchedBy(func(u models.ApplicationPacketUpdate) bool {
		return u.CoverLetter.Set && u.CoverLetter.Value == nil &&
			u.Questions.Set && len(u.Questions.Value) == 1 &&
			u.Questions.Value[0].Question == "Why?" &&
			u.Questions.Value[0].Answer != nil &&
			*u.Questions.Value[0].Answer == "  Authored\n"
	})).Return(&draft, nil).Once()

	patchRec := httptest.NewRecorder()
	router.ServeHTTP(patchRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPatch,
		"/api/applications/7",
		bytes.NewBufferString(`{"cover_letter":null,"questions":[{"question":"  Why? ","answer":"  Authored\n"}]}`),
	))
	require.Equal(t, http.StatusOK, patchRec.Code)

	svc.EXPECT().RegenerateApplication(mock.Anything, 7, models.ApplicationGenerationRequest{
		GenerateCoverLetter: true,
		GenerateAnswers:     false,
		Questions:           []string{},
	}).Return(&draft, nil).Once()

	regenRec := httptest.NewRecorder()
	router.ServeHTTP(regenRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPost,
		"/api/applications/7/generation",
		bytes.NewBufferString(`{"generate_answers":false}`),
	))
	require.Equal(t, http.StatusOK, regenRec.Code)
}

func TestApplicationHandlerValidationAndErrorMapping(t *testing.T) {
	svc := mocks.NewMockApplicationService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewApplicationHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	matchID := uuid.New()
	collection := "/api/matches/" + matchID.String() + "/applications"

	for _, body := range []string{
		`{}`,
		`{"generate_cover_letter":false,"generate_answers":false}`,
		`{"questions":null}`,
		`{"questions":["   "]}`,
		`{"questions":["Why?"],"match_id":"` + matchID.String() + `"}`,
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, collection, bytes.NewBufferString(body)))
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	}

	for _, body := range []string{
		`{}`,
		`{"questions":null}`,
		`{"questions":[{"question":"Why?","extra":true}]}`,
		`{"extra":true}`,
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/applications/7", bytes.NewBufferString(body)))
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	}

	svc.EXPECT().CreateApplication(mock.Anything, matchID, mock.Anything).Return(nil, services.ErrMatchNotFound).Once()

	notFoundMatchRec := httptest.NewRecorder()
	router.ServeHTTP(notFoundMatchRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, collection, bytes.NewBufferString(`{"questions":["Why?"]}`)))
	assert.Equal(t, http.StatusNotFound, notFoundMatchRec.Code)
	assert.JSONEq(t, `{"detail":"Match not found."}`, notFoundMatchRec.Body.String())

	svc.EXPECT().GetApplication(mock.Anything, 99).Return(nil, services.ErrApplicationNotFound).Once()

	notFoundAppRec := httptest.NewRecorder()
	router.ServeHTTP(notFoundAppRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/applications/99", nil))
	assert.Equal(t, http.StatusNotFound, notFoundAppRec.Code)
	assert.JSONEq(t, `{"detail":"Application not found."}`, notFoundAppRec.Body.String())

	svc.EXPECT().RegenerateApplication(mock.Anything, 7, mock.Anything).Return(nil, services.ErrApplicationGenerationFailed).Once()

	genFailRec := httptest.NewRecorder()
	router.ServeHTTP(genFailRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/applications/7/generation", bytes.NewBufferString(`{"generate_answers":false}`)))
	assert.Equal(t, http.StatusBadGateway, genFailRec.Code)

	svc.EXPECT().GetApplication(mock.Anything, 7).Return(nil, errors.New("unexpected db error")).Once()
	logger.EXPECT().Error("failed to get application", mock.Anything).Once()

	internalRec := httptest.NewRecorder()
	router.ServeHTTP(internalRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/applications/7", nil))
	assert.Equal(t, http.StatusInternalServerError, internalRec.Code)
}
