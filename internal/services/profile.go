package services

import (
	"context"
	"errors"
	"fmt"

	"dorker/internal/logger"
	"dorker/internal/models"
	"dorker/internal/repositories"
)

// ProfileRepository defines persistence operations needed by ProfileService.
type ProfileRepository interface {
	GetProfile(ctx context.Context, userID int) (*models.UserProfile, error)
	UpdateProfile(ctx context.Context, userID int, update models.ProfileUpdate) (*models.UserProfile, error)
}

// ProfileService manages the configured owner's structured application profile.
type ProfileService struct {
	repo   ProfileRepository
	logger logger.Logger
	userID int
}

// NewProfileService constructs an owner-scoped ProfileService.
func NewProfileService(repo ProfileRepository, logger logger.Logger, userID int) (*ProfileService, error) {
	if repo == nil {
		return nil, ErrNilRepository
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	if userID <= 0 {
		return nil, ErrInvalidUserID
	}

	return &ProfileService{
		repo:   repo,
		logger: logger,
		userID: userID,
	}, nil
}

// GetProfile returns the persisted profile for the configured owner.
func (s *ProfileService) GetProfile(ctx context.Context) (*models.UserProfile, error) {
	profile, err := s.repo.GetProfile(ctx, s.userID)
	if err != nil {
		s.logger.ErrorContext(ctx, "load owner profile failed", "user_id", s.userID, "error", err)

		return nil, mapProfileRepositoryError(err)
	}

	return profile, nil
}

// UpdateProfile applies partial updates to the configured owner's profile.
func (s *ProfileService) UpdateProfile(
	ctx context.Context, update models.ProfileUpdate,
) (*models.UserProfile, error) {
	profile, err := s.repo.UpdateProfile(ctx, s.userID, update)
	if err != nil {
		s.logger.ErrorContext(ctx, "update owner profile failed", "user_id", s.userID, "error", err)

		return nil, mapProfileRepositoryError(err)
	}

	return profile, nil
}

func mapProfileRepositoryError(err error) error {
	switch {
	case errors.Is(err, repositories.ErrProfileNotFound):
		return fmt.Errorf("%w: %s", ErrProfileNotFound, err.Error())
	case errors.Is(err, repositories.ErrInvalidProfile):
		return fmt.Errorf("%w: %s", ErrInvalidProfile, err.Error())
	case errors.Is(err, repositories.ErrProfileEvidenceNotFound):
		return fmt.Errorf("%w: %s", ErrProfileEvidenceNotFound, err.Error())
	default:
		return err
	}
}
