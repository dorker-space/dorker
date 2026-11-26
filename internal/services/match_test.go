package services_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/repositories"
	"dorker/internal/services"
	"dorker/internal/services/mocks"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchServiceConstructorAndQueries(t *testing.T) {
	logger := logmocks.NewMockLogger(t)
	_, err := services.NewMatchService(nil, logger)
	require.ErrorIs(t, err, services.ErrNilRepository)

	repo := mocks.NewMockMatchRepository(t)
	_, err = services.NewMatchService(repo, nil)
	require.ErrorIs(t, err, services.ErrNilLogger)

	svc, err := services.NewMatchService(repo, logger)
	require.NoError(t, err)

	now := time.Now().UTC()
	matchID := uuid.New()
	persistedJob := models.Job{
		ID: "job-1",
		Match: &models.MatchedJob{
			ID:              matchID,
			JobID:           "job-1",
			SuitabilityTier: models.Suitable,
			PipelineStatus:  models.Pending,
			CreatedAt:       &now,
			JobSummary: &models.JobAnalytics{
				Summary: "Summary",
				Pros:    "First\n\nSecond\n\n ",
				Cons:    "Risk",
			},
		},
	}

	repo.EXPECT().GetMatches(t.Context(), []models.SuitabilityTier{models.Runway}, []string{"APPLIED"}, 50, 0).
		Return([]models.Job{persistedJob}, 1, nil).Once()

	matches, total, err := svc.ListMatches(t.Context(), []models.SuitabilityTier{models.Runway}, []models.PipelineStatus{models.Applied}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	require.Len(t, matches, 1)
	assert.Equal(t, &now, matches[0].UpdatedAt)
	assert.Equal(t, []string{"First", "Second"}, matches[0].JobSummary.ProsParagraphs())
	assert.Equal(t, []string{"Risk"}, matches[0].JobSummary.ConsParagraphs())

	repo.EXPECT().GetApplicationMatches(t.Context(), ([]models.SuitabilityTier)(nil), ([]string)(nil), 25, 5).
		Return([]models.Job{persistedJob}, 1, nil).Once()

	appMatches, total, err := svc.ListApplicationMatches(t.Context(), nil, nil, 25, 5)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	require.Len(t, appMatches, 1)

	repo.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(&persistedJob, nil).Once()

	byID, err := svc.GetMatchByID(t.Context(), matchID)
	require.NoError(t, err)
	assert.Equal(t, matchID, byID.ID)

	missingID := uuid.New()
	repo.EXPECT().GetJobByMatchID(t.Context(), missingID).Return(nil, nil).Once()

	_, err = svc.GetMatchByID(t.Context(), missingID)
	require.ErrorIs(t, err, services.ErrMatchNotFound)

	unpersisted := models.Job{ID: "job-2", Match: &models.MatchedJob{ID: matchID}}
	repo.EXPECT().GetLatestMatchByJobID(t.Context(), "job-2").Return(&unpersisted, nil).Once()

	_, err = svc.GetMatchByJobID(t.Context(), "job-2")
	require.ErrorIs(t, err, services.ErrUnpersistedMatch)

	repo.EXPECT().GetMatchesStats(t.Context(), ([]string)(nil)).Return(models.MatchCounts{Suitable: 3}, nil).Once()

	counts, err := svc.GetCounts(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, 3, counts.Suitable)

	repo.EXPECT().GetMatchesStats(t.Context(), []string{}).Return(models.MatchCounts{}, nil).Once()

	emptyCounts, err := svc.GetCounts(t.Context(), []models.PipelineStatus{})
	require.NoError(t, err)
	assert.Zero(t, emptyCounts.Suitable)
}

func TestMatchServiceLogsQueryErrors(t *testing.T) {
	repo := mocks.NewMockMatchRepository(t)
	log := logmocks.NewMockLogger(t)
	svc, err := services.NewMatchService(repo, log)
	require.NoError(t, err)

	failure := errors.New("query failed")
	repo.EXPECT().GetMatches(t.Context(), ([]models.SuitabilityTier)(nil), ([]string)(nil), 10, 0).
		Return(nil, 0, failure).Once()
	log.EXPECT().ErrorContext(t.Context(), "list matches failed", []any{"error", failure}).Once()

	_, _, err = svc.ListMatches(t.Context(), nil, nil, 10, 0)
	require.ErrorIs(t, err, failure)

	repo.EXPECT().GetApplicationMatches(t.Context(), ([]models.SuitabilityTier)(nil), ([]string)(nil), 10, 0).
		Return(nil, 0, failure).Once()
	log.EXPECT().ErrorContext(t.Context(), "list application matches failed", []any{"error", failure}).Once()

	_, _, err = svc.ListApplicationMatches(t.Context(), nil, nil, 10, 0)
	require.ErrorIs(t, err, failure)
}

func TestMatchServiceDebugReportAndStatus(t *testing.T) {
	repo := mocks.NewMockMatchRepository(t)
	logger := logmocks.NewMockLogger(t)

	svc, err := services.NewMatchService(repo, logger)
	require.NoError(t, err)

	matchID := uuid.New()
	rawDebug := `{"ok":true}`
	repo.EXPECT().GetMatchDebug(t.Context(), matchID).Return(&rawDebug, nil).Once()

	debug, err := svc.GetDebug(t.Context(), matchID)
	require.NoError(t, err)
	require.NotNil(t, debug)
	assert.Equal(t, rawDebug, *debug)

	repo.EXPECT().GetMatchDebug(t.Context(), matchID).Return(nil, repositories.ErrMatchNotFound).Once()

	_, err = svc.GetDebug(t.Context(), matchID)
	require.ErrorIs(t, err, services.ErrMatchNotFound)

	err = svc.Report(t.Context(), matchID, "   ")
	require.ErrorIs(t, err, services.ErrInvalidReportMessage)

	err = svc.Report(t.Context(), matchID, strings.Repeat("a", 16001))
	require.ErrorIs(t, err, services.ErrInvalidReportMessage)

	repo.EXPECT().ReportMatch(t.Context(), matchID, "Wrong location").Return(nil).Once()
	require.NoError(t, svc.Report(t.Context(), matchID, " Wrong location "))

	repo.EXPECT().ReportMatch(t.Context(), matchID, "Missing").Return(repositories.ErrMatchNotFound).Once()
	require.ErrorIs(t, svc.Report(t.Context(), matchID, "Missing"), services.ErrMatchNotFound)

	err = svc.UpdatePipelineStatus(t.Context(), matchID, models.PipelineStatus("BOGUS"))
	require.Error(t, err)

	repo.EXPECT().UpdatePipelineStatus(t.Context(), matchID, models.Applied).Return(nil).Once()
	require.NoError(t, svc.UpdatePipelineStatus(t.Context(), matchID, models.Applied))

	repo.EXPECT().UpdatePipelineStatus(t.Context(), matchID, models.Ignored).Return(repositories.ErrMatchNotFound).Once()
	require.ErrorIs(t, svc.UpdatePipelineStatus(t.Context(), matchID, models.Ignored), services.ErrMatchNotFound)
}
