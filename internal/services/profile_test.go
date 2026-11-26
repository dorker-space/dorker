package services_test

import (
	"errors"
	"testing"

	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/repositories"
	"dorker/internal/services"
	"dorker/internal/services/mocks"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMockLogger(t *testing.T) {
	logger := logmocks.NewMockLogger(t)
	require.NotNil(t, logger)

	logger.EXPECT().Info("service initialized", []any{"component", "profile"}).Once()
	logger.Info("service initialized", "component", "profile")
}

func TestProfileServiceConstructorValidation(t *testing.T) {
	repo := mocks.NewMockProfileRepository(t)
	logger := logmocks.NewMockLogger(t)

	_, err := services.NewProfileService(nil, logger, 17)
	require.ErrorIs(t, err, services.ErrNilRepository)

	_, err = services.NewProfileService(repo, nil, 17)
	require.ErrorIs(t, err, services.ErrNilLogger)

	_, err = services.NewProfileService(repo, logger, 0)
	require.ErrorIs(t, err, services.ErrInvalidUserID)
}

func TestProfileServiceGetUpdateAndErrorTranslation(t *testing.T) {
	repo := mocks.NewMockProfileRepository(t)
	logger := logmocks.NewMockLogger(t)

	svc, err := services.NewProfileService(repo, logger, 17)
	require.NoError(t, err)

	expectedProfile := &models.UserProfile{ID: 17}
	repo.EXPECT().GetProfile(t.Context(), 17).Return(expectedProfile, nil).Once()

	got, err := svc.GetProfile(t.Context())
	require.NoError(t, err)
	assert.Equal(t, expectedProfile, got)

	update := models.ProfileUpdate{
		FirstName: models.Optional[*string]{Set: true, Value: ptrString("Ada")},
	}
	repo.EXPECT().UpdateProfile(t.Context(), 17, update).Return(expectedProfile, nil).Once()

	updated, err := svc.UpdateProfile(t.Context(), update)
	require.NoError(t, err)
	assert.Equal(t, expectedProfile, updated)

	for _, tc := range []struct {
		name     string
		repoErr  error
		expected error
	}{
		{name: "not found", repoErr: repositories.ErrProfileNotFound, expected: services.ErrProfileNotFound},
		{name: "invalid", repoErr: repositories.ErrInvalidProfile, expected: services.ErrInvalidProfile},
		{name: "missing evidence", repoErr: repositories.ErrProfileEvidenceNotFound, expected: services.ErrProfileEvidenceNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo.EXPECT().UpdateProfile(t.Context(), 17, update).Return(nil, tc.repoErr).Once()
			logger.EXPECT().ErrorContext(t.Context(), "update owner profile failed", []any{"user_id", 17, "error", tc.repoErr}).Once()

			_, err := svc.UpdateProfile(t.Context(), update)
			require.ErrorIs(t, err, tc.expected)
		})
	}

	unexpectedErr := errors.New("connection lost")
	repo.EXPECT().GetProfile(t.Context(), 17).Return(nil, unexpectedErr).Once()
	logger.EXPECT().ErrorContext(t.Context(), "load owner profile failed", []any{"user_id", 17, "error", unexpectedErr}).Once()

	_, err = svc.GetProfile(t.Context())
	require.ErrorIs(t, err, unexpectedErr)
}

func ptrString(s string) *string {
	return &s
}
