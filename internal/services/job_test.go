package services_test

import (
	"errors"
	"testing"
	"time"

	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/services"
	"dorker/internal/services/mocks"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestJobServiceConstructorsAndReads(t *testing.T) {
	logger := logmocks.NewMockLogger(t)
	repo := mocks.NewMockJobRepository(t)

	_, err := services.NewJobService(nil, logger)
	require.ErrorIs(t, err, services.ErrNilRepository)

	_, err = services.NewJobService(repo, nil)
	require.ErrorIs(t, err, services.ErrNilLogger)

	_, err = services.NewJobService(repo, logger, services.WithJobScraping(nil, nil, nil, nil, nil))
	require.ErrorIs(t, err, services.ErrNilMatchRepository)

	svc, err := services.NewJobService(repo, logger)
	require.NoError(t, err)

	jobURL := "https://example.org/jobs/1"
	ats := "custom"
	validJob := models.Job{ID: "job-1", Title: "Go Engineer", URL: &jobURL, ATS: &ats}

	repo.EXPECT().ListJobs(t.Context(), 50, 0).Return([]models.Job{validJob}, 1, nil).Once()

	jobs, total, err := svc.ListJobs(t.Context(), 50, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	require.Len(t, jobs, 1)

	repo.EXPECT().GetJobByID(t.Context(), "job-1").Return(&validJob, nil).Once()

	got, err := svc.GetJobByID(t.Context(), "job-1")
	require.NoError(t, err)
	assert.Equal(t, "job-1", got.ID)

	repo.EXPECT().GetJobByID(t.Context(), "missing").Return(nil, nil).Once()

	_, err = svc.GetJobByID(t.Context(), "missing")
	require.ErrorIs(t, err, services.ErrJobNotFound)

	incomplete := models.Job{ID: "broken", Title: "Broken"}
	repo.EXPECT().GetJobByID(t.Context(), "broken").Return(&incomplete, nil).Once()

	_, err = svc.GetJobByID(t.Context(), "broken")
	require.ErrorIs(t, err, services.ErrIncompleteJobMetadata)

	_, _, err = svc.ScrapeJob(t.Context(), "https://example.org/jobs/2")
	require.ErrorIs(t, err, services.ErrJobScraperNotConfigured)
}

func TestJobServiceScrapeJobWorkflowAndErrors(t *testing.T) {
	repo := mocks.NewMockJobRepository(t)
	matches := mocks.NewMockJobMatchRepository(t)
	classifier := mocks.NewMockJobClassifier(t)
	profile := mocks.NewMockLegacyProfileSnapshot(t)
	scraper := mocks.NewMockJobScraper(t)
	signal := mocks.NewMockSummarySignal(t)
	logger := logmocks.NewMockLogger(t)

	svc, err := services.NewJobService(
		repo,
		logger,
		services.WithJobScraping(matches, classifier, profile, scraper, signal),
	)
	require.NoError(t, err)

	targetURL := "https://example.org/careers/backend"
	jobURL := targetURL
	ats := "custom"
	scraped := models.ScrapedJob{ID: "job-7", ATS: ats, URL: targetURL, Title: "Backend", CompanyID: -1}
	savedJob := models.Job{ID: "job-7", Title: "Backend", URL: &jobURL, ATS: &ats}
	matchID := uuid.New()
	now := time.Now().UTC()

	// 1. Successful non-rejected scrape triggers SummarySignal.Notify and reloads match.
	matched := &models.MatchedJob{ID: matchID, JobID: "job-7", SuitabilityTier: models.Suitable, PipelineStatus: models.Pending}
	persistedMatch := &models.MatchedJob{ID: matchID, JobID: "job-7", SuitabilityTier: models.Suitable, PipelineStatus: models.Pending, CreatedAt: &now}
	hydrated := models.Job{ID: "job-7", Title: "Backend", URL: &jobURL, ATS: &ats, Match: persistedMatch}

	scraper.EXPECT().Scrape(t.Context(), targetURL).Return(scraped, nil).Once()
	repo.EXPECT().SaveJob(t.Context(), scraped).Return(&savedJob, nil).Once()
	classifier.EXPECT().Classify(t.Context(), savedJob, profile).Return(matched, nil).Once()
	matches.EXPECT().SaveMatch(t.Context(), *matched).Return(persistedMatch, nil).Once()
	signal.EXPECT().Notify().Once()
	matches.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(&hydrated, nil).Once()

	gotJob, gotMatch, err := svc.ScrapeJob(t.Context(), targetURL)
	require.NoError(t, err)
	assert.Equal(t, "job-7", gotJob.ID)
	assert.Equal(t, matchID, gotMatch.ID)

	// 2. Rejected match must NOT trigger SummarySignal.Notify, and fallback timestamp works if reload returns nil.
	rejected := &models.MatchedJob{ID: matchID, JobID: "job-7", SuitabilityTier: models.Rejected, PipelineStatus: models.Pending}

	scraper.EXPECT().Scrape(t.Context(), targetURL).Return(scraped, nil).Once()
	repo.EXPECT().SaveJob(t.Context(), scraped).Return(&savedJob, nil).Once()
	classifier.EXPECT().Classify(t.Context(), savedJob, profile).Return(rejected, nil).Once()
	matches.EXPECT().SaveMatch(t.Context(), *rejected).Return(rejected, nil).Once()
	matches.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(nil, nil).Once()

	_, gotRejected, err := svc.ScrapeJob(t.Context(), targetURL)
	require.NoError(t, err)
	assert.Equal(t, models.Rejected, gotRejected.SuitabilityTier)
	assert.NotNil(t, gotRejected.CreatedAt)

	// 3. Login wall preserves LoginWallError without wrapping ErrJobScrapeFailed.
	loginErr := &services.LoginWallError{Message: "Sign in required"}
	scraper.EXPECT().Scrape(t.Context(), targetURL).Return(models.ScrapedJob{}, loginErr).Once()
	logger.EXPECT().Warn("login wall blocked job URL", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Once()

	_, _, err = svc.ScrapeJob(t.Context(), targetURL)

	var lw *services.LoginWallError
	require.ErrorAs(t, err, &lw)
	assert.NotErrorIs(t, err, services.ErrJobScrapeFailed)

	// 4. Generic scraper and classifier failures translate to ErrJobScrapeFailed.
	scraper.EXPECT().Scrape(t.Context(), targetURL).Return(models.ScrapedJob{}, errors.New("network error")).Once()
	logger.EXPECT().Error("failed to scrape job URL", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Once()

	_, _, err = svc.ScrapeJob(t.Context(), targetURL)
	require.ErrorIs(t, err, services.ErrJobScrapeFailed)

	scraper.EXPECT().Scrape(t.Context(), targetURL).Return(scraped, nil).Once()
	repo.EXPECT().SaveJob(t.Context(), scraped).Return(&savedJob, nil).Once()
	classifier.EXPECT().Classify(t.Context(), savedJob, profile).Return(nil, errors.New("typesafe error")).Once()
	logger.EXPECT().Error("failed to classify scraped job", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Once()

	_, _, err = svc.ScrapeJob(t.Context(), targetURL)
	require.ErrorIs(t, err, services.ErrJobScrapeFailed)
}
