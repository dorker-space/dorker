package handlers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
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

func TestProfileHandlerConstructorValidation(t *testing.T) {
	svc := mocks.NewMockProfileService(t)
	logger := logmocks.NewMockLogger(t)

	_, err := handlers.NewProfileHandler(nil, logger)
	require.ErrorIs(t, err, handlers.ErrNilService)

	_, err = handlers.NewProfileHandler(svc, nil)
	require.ErrorIs(t, err, handlers.ErrNilLogger)
}

func TestProfileHandlerOptionsReadAndPatchContracts(t *testing.T) {
	svc := mocks.NewMockProfileService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewProfileHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	// GET /api/profile/options returns sorted ISO country codes and IANA timezones.
	optRec := httptest.NewRecorder()
	router.ServeHTTP(optRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/profile/options", nil))
	require.Equal(t, http.StatusOK, optRec.Code)

	var opts models.ProfileOptions
	require.NoError(t, json.Unmarshal(optRec.Body.Bytes(), &opts))
	assert.Contains(t, opts.Countries, "UA")
	assert.Contains(t, opts.Countries, "US")
	assert.NotContains(t, opts.Countries, "EU")
	assert.Contains(t, opts.Timezones, "UTC")
	assert.NotContains(t, opts.Timezones, "Local")

	// GET /api/profile.
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	profile := models.UserProfile{
		ID:        17,
		CreatedAt: now,
		UpdatedAt: now,
		ProfileDetails: models.ProfileDetails{
			Skills: []string{"Go"},
		},
	}

	svc.EXPECT().GetProfile(mock.Anything).Return(&profile, nil).Once()

	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/profile", nil))
	require.Equal(t, http.StatusOK, getRec.Code)

	// PATCH /api/profile assigns UUIDv7 to nested records without id while preserving omitted vs null fields.
	svc.EXPECT().UpdateProfile(mock.Anything, mock.MatchedBy(func(u models.ProfileUpdate) bool {
		return u.Name.Set && u.Name.Value == nil &&
			!u.FirstName.Set &&
			u.ProfileLinks.Set && len(u.ProfileLinks.Value) == 0 &&
			u.Education.Set && len(u.Education.Value) == 1 &&
			u.Education.Value[0].ID.Version() == 7
	})).Return(&profile, nil).Once()

	patchRec := httptest.NewRecorder()
	router.ServeHTTP(patchRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPatch,
		"/api/profile",
		bytes.NewBufferString(`{"name":null,"profile_links":[],"education":[{"institution":"Synthetic School"}]}`),
	))
	require.Equal(t, http.StatusOK, patchRec.Code)

	// Invalid payloads rejected before hitting service.
	for _, body := range []string{
		`{}`,
		`null`,
		`{"id":100}`,
		`{"education":null}`,
		`{"education":[{"extra":true}]}`,
		`{"skills":[null]}`,
		`{"education":[{"id":null,"institution":"X"}]}`,
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/profile", bytes.NewBufferString(body)))
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	}

	// Explicit all-zero UUID in nested record is preserved.
	svc.EXPECT().UpdateProfile(mock.Anything, mock.MatchedBy(func(u models.ProfileUpdate) bool {
		return u.Languages.Set && len(u.Languages.Value) == 1 && u.Languages.Value[0].ID == uuid.Nil
	})).Return(&profile, nil).Once()

	zeroIDRec := httptest.NewRecorder()
	router.ServeHTTP(zeroIDRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPatch,
		"/api/profile",
		bytes.NewBufferString(`{"languages":[{"id":"00000000-0000-0000-0000-000000000000","language":"English"}]}`),
	))
	require.Equal(t, http.StatusOK, zeroIDRec.Code)

	// Service validation & not found errors map cleanly.
	svc.EXPECT().UpdateProfile(mock.Anything, mock.Anything).Return(nil, fmt.Errorf("%w: invalid timezone", services.ErrInvalidProfile)).Once()

	invalidSvcRec := httptest.NewRecorder()
	router.ServeHTTP(invalidSvcRec, httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/profile", bytes.NewBufferString(`{"timezone":"Bad/Zone"}`)))
	assert.Equal(t, http.StatusUnprocessableEntity, invalidSvcRec.Code)

	svc.EXPECT().GetProfile(mock.Anything).Return(nil, services.ErrProfileNotFound).Once()

	missingRec := httptest.NewRecorder()
	router.ServeHTTP(missingRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/profile", nil))
	assert.Equal(t, http.StatusNotFound, missingRec.Code)
}
