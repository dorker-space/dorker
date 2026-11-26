package services_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/repositories"
	"dorker/internal/services"
	"dorker/internal/services/mocks"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestApplicationServiceCreateListGetUpdateAndValidation(t *testing.T) {
	repo := mocks.NewMockApplicationPacketRepository(t)
	matches := mocks.NewMockMatchLookupRepository(t)
	classifier := mocks.NewMockProfileMaterialClassifier(t)
	profile := mocks.NewMockLegacyProfileSnapshot(t)
	generator := mocks.NewMockApplicationGenerator(t)
	logger := logmocks.NewMockLogger(t)

	_, err := services.NewApplicationService(nil, matches, classifier, profile, generator, logger)
	require.ErrorIs(t, err, services.ErrNilRepository)

	svc, err := services.NewApplicationService(repo, matches, classifier, profile, generator, logger)
	require.NoError(t, err)

	matchID := uuid.New()
	now := time.Now().UTC()
	sourceJob := models.Job{
		ID:        "job-1",
		Title:     "Go Engineer",
		Questions: []string{"Never use implicitly"},
		Match:     &models.MatchedJob{ID: matchID, JobID: "job-1", CreatedAt: &now},
	}

	// Reject invalid generation requests before touching repositories.
	_, err = svc.CreateApplication(t.Context(), matchID, models.ApplicationGenerationRequest{})
	require.ErrorIs(t, err, services.ErrInvalidApplicationGenerationRequest)

	_, err = svc.CreateApplication(t.Context(), matchID, models.ApplicationGenerationRequest{
		GenerateAnswers: true,
		Questions:       []string{},
	})
	require.ErrorIs(t, err, services.ErrInvalidApplicationGenerationRequest)

	// CreateApplication trims request questions, leaves source job untouched, and persists generated output.
	matches.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(&sourceJob, nil).Once()
	classifier.EXPECT().Classify(t.Context(), mock.Anything, profile).Return(&models.ApplicationPacket{
		JobID:     "job-1",
		MatchID:   matchID,
		Materials: []models.Material{{ID: "exp.1", Text: "Go experience"}},
	}, nil).Once()

	letter := "Cover letter text"
	ans := " Answer "
	debug := `{"model":"gpt"}`
	generator.EXPECT().GenerateSync(t.Context(), models.RequestedGeneration{
		CoverLetter: true,
		Questions:   true,
	}, mock.MatchedBy(func(job models.Job) bool {
		return len(job.Questions) == 1 && job.Questions[0] == "Why?" && job.Application != nil
	})).Return(&models.GeneratedApplication{
		CoverLetter: &letter,
		Questions:   []models.Question{{Question: " Why? ", Answer: &ans}},
		Debug:       &debug,
	}, nil).Once()

	repo.EXPECT().SavePacket(t.Context(), mock.MatchedBy(func(packet *models.ApplicationPacket) bool {
		return packet.ID == 0 &&
			packet.MatchID == matchID &&
			packet.JobID == "job-1" &&
			packet.CoverLetter != nil &&
			*packet.CoverLetter == letter &&
			len(packet.Questions) == 1 &&
			packet.Questions[0].Question == "Why?"
	})).RunAndReturn(func(_ context.Context, packet *models.ApplicationPacket) (*models.ApplicationPacket, error) {
		saved := *packet
		saved.ID = 42
		saved.CreatedAt = &now

		return &saved, nil
	}).Once()

	created, err := svc.CreateApplication(t.Context(), matchID, models.ApplicationGenerationRequest{
		GenerateCoverLetter: true,
		GenerateAnswers:     true,
		Questions:           []string{" Why? "},
	})
	require.NoError(t, err)
	assert.Equal(t, 42, created.ID)
	assert.Equal(t, []string{"Never use implicitly"}, sourceJob.Questions)

	// Reject mismatched question alignment without calling SavePacket.
	matches.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(&sourceJob, nil).Once()
	classifier.EXPECT().Classify(t.Context(), mock.Anything, profile).Return(&models.ApplicationPacket{
		JobID: "job-1", MatchID: matchID,
	}, nil).Once()
	generator.EXPECT().GenerateSync(t.Context(), mock.Anything, mock.Anything).Return(&models.GeneratedApplication{
		Questions: []models.Question{{Question: "Different question", Answer: &ans}},
	}, nil).Once()
	logger.EXPECT().Error("application generation output invalid", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Once()

	_, err = svc.CreateApplication(t.Context(), matchID, models.ApplicationGenerationRequest{
		GenerateAnswers: true,
		Questions:       []string{"Original question"},
	})
	require.ErrorIs(t, err, services.ErrApplicationGenerationFailed)

	// ListApplications & GetApplication error translation.
	repo.EXPECT().ListPackets(t.Context(), matchID, 10, 0).Return(nil, 0, repositories.ErrMatchNotFound).Once()

	_, _, err = svc.ListApplications(t.Context(), matchID, 10, 0)
	require.ErrorIs(t, err, services.ErrMatchNotFound)

	repo.EXPECT().GetPacketByID(t.Context(), 999).Return(nil, nil).Once()

	_, err = svc.GetApplication(t.Context(), 999)
	require.ErrorIs(t, err, services.ErrApplicationNotFound)

	// UpdateApplication rejects empty update and preserves untrimmed answers while trimming question text.
	_, err = svc.UpdateApplication(t.Context(), 42, models.ApplicationPacketUpdate{})
	require.ErrorIs(t, err, services.ErrInvalidApplicationUpdate)

	exactAnswer := " Exact\n "

	repo.EXPECT().UpdatePacket(t.Context(), 42, mock.MatchedBy(func(u models.ApplicationPacketUpdate) bool {
		return u.CoverLetter.Set && u.CoverLetter.Value == nil &&
			u.Questions.Set && len(u.Questions.Value) == 1 &&
			u.Questions.Value[0].Question == "Custom" &&
			u.Questions.Value[0].Answer != nil &&
			*u.Questions.Value[0].Answer == " Exact\n "
	})).Return(created, nil).Once()

	_, err = svc.UpdateApplication(t.Context(), 42, models.ApplicationPacketUpdate{
		CoverLetter: models.Optional[*string]{Set: true, Value: nil},
		Questions: models.Optional[[]models.Question]{
			Set:   true,
			Value: []models.Question{{Question: " Custom ", Answer: &exactAnswer}},
		},
	})
	require.NoError(t, err)
}

func TestApplicationServiceRegenerateReusesMaterialsAndSerializesPerID(t *testing.T) {
	repo := mocks.NewMockApplicationPacketRepository(t)
	matches := mocks.NewMockMatchLookupRepository(t)
	classifier := mocks.NewMockProfileMaterialClassifier(t)
	profile := mocks.NewMockLegacyProfileSnapshot(t)
	generator := mocks.NewMockApplicationGenerator(t)
	logger := logmocks.NewMockLogger(t)

	svc, err := services.NewApplicationService(repo, matches, classifier, profile, generator, logger)
	require.NoError(t, err)

	matchID := uuid.New()
	now := time.Now().UTC()
	existing := models.ApplicationPacket{
		ID:        7,
		JobID:     "job-1",
		MatchID:   matchID,
		Materials: []models.Material{{ID: "saved.1", Text: "Saved material"}},
		CreatedAt: &now,
	}
	job := models.Job{ID: "job-1", Title: "Go Engineer", Match: &models.MatchedJob{ID: matchID, JobID: "job-1", CreatedAt: &now}}

	entered := make(chan struct{})
	release := make(chan struct{})

	repo.EXPECT().GetPacketByID(t.Context(), 7).Return(&existing, nil).Once()
	matches.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(&job, nil).Once()
	generator.EXPECT().GenerateSync(t.Context(), models.RequestedGeneration{CoverLetter: true}, mock.Anything).
		RunAndReturn(func(_ context.Context, _ models.RequestedGeneration, j models.Job) (*models.GeneratedApplication, error) {
			assert.Equal(t, existing.Materials, j.Application.Materials)
			close(entered)
			<-release

			letter := "Generated"

			return &models.GeneratedApplication{CoverLetter: &letter}, nil
		}).Once()

	var step atomic.Int32

	repo.EXPECT().UpdatePacket(t.Context(), 7, mock.MatchedBy(func(u models.ApplicationPacketUpdate) bool {
		return u.CoverLetter.Set && !u.Questions.Set && u.CoverLetter.Value != nil && *u.CoverLetter.Value == "Generated"
	})).RunAndReturn(func(_ context.Context, _ int, _ models.ApplicationPacketUpdate) (*models.ApplicationPacket, error) {
		assert.Equal(t, int32(1), step.Add(1))

		return &existing, nil
	}).Once()

	manual := "Manual"

	repo.EXPECT().UpdatePacket(t.Context(), 7, mock.MatchedBy(func(u models.ApplicationPacketUpdate) bool {
		return u.CoverLetter.Set && u.CoverLetter.Value != nil && *u.CoverLetter.Value == "Manual"
	})).RunAndReturn(func(_ context.Context, _ int, _ models.ApplicationPacketUpdate) (*models.ApplicationPacket, error) {
		assert.Equal(t, int32(2), step.Add(1))

		return &existing, nil
	}).Once()

	// Concurrent update on a DIFFERENT application ID (8) must not be blocked by ID 7.
	repo.EXPECT().UpdatePacket(t.Context(), 8, mock.Anything).Return(&existing, nil).Once()

	regenDone := make(chan error, 1)

	go func() {
		_, regenErr := svc.RegenerateApplication(t.Context(), 7, models.ApplicationGenerationRequest{GenerateCoverLetter: true})
		regenDone <- regenErr
	}()

	<-entered

	_, err = svc.UpdateApplication(t.Context(), 8, models.ApplicationPacketUpdate{
		CoverLetter: models.Optional[*string]{Set: true, Value: &manual},
	})
	require.NoError(t, err)

	editDone := make(chan error, 1)

	go func() {
		_, editErr := svc.UpdateApplication(t.Context(), 7, models.ApplicationPacketUpdate{
			CoverLetter: models.Optional[*string]{Set: true, Value: &manual},
		})
		editDone <- editErr
	}()

	select {
	case editErr := <-editDone:
		t.Fatalf("manual edit on ID 7 should wait until regeneration finishes: %v", editErr)
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	require.NoError(t, <-regenDone)
	require.NoError(t, <-editDone)
	assert.Equal(t, int32(2), step.Load())

	// Regenerate error leaves existing packet unmodified.
	repo.EXPECT().GetPacketByID(t.Context(), 7).Return(&existing, nil).Once()
	matches.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(&job, nil).Once()
	generator.EXPECT().GenerateSync(t.Context(), mock.Anything, mock.Anything).Return(nil, errors.New("api down")).Once()
	logger.EXPECT().Error("application generation failed", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Once()

	_, err = svc.RegenerateApplication(t.Context(), 7, models.ApplicationGenerationRequest{GenerateCoverLetter: true})
	require.ErrorIs(t, err, services.ErrApplicationGenerationFailed)
}
