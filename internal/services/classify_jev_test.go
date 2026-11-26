package services_test

import (
	"context"
	"testing"

	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/services"
	"dorker/internal/services/mocks"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestJobTierClassifierScoringAndHardGate(t *testing.T) {
	log := logmocks.NewMockLogger(t)
	_, err := services.NewJobTierClassifier(nil, log)
	require.ErrorIs(t, err, services.ErrNilTypeSafeClient)

	client := mocks.NewMockTypeSafeClient(t)
	_, err = services.NewJobTierClassifier(client, nil)
	require.ErrorIs(t, err, services.ErrNilLogger)

	profile := mocks.NewMockLegacyProfileSnapshot(t)
	clf, err := services.NewJobTierClassifier(client, log)
	require.NoError(t, err)

	job := models.Job{ID: "job-1", Title: "Go Backend Engineer", Description: "Distributed systems"}

	for _, tc := range []struct {
		name         string
		tech         float64
		strategy     float64
		locNoul      float64
		expectedTier models.SuitabilityTier
		reasonSub    string
	}{
		{name: "location hard gate", tech: 4, strategy: 4, locNoul: 0.61, expectedTier: models.Rejected, reasonSub: "Location explicitly prohibited"},
		{name: "suitable", tech: 3, strategy: 3, locNoul: 0.60, expectedTier: models.Suitable},
		{name: "stretch", tech: 2, strategy: 3, locNoul: 0.10, expectedTier: models.Stretch},
		{name: "runway", tech: 2, strategy: 2, locNoul: 0.10, expectedTier: models.Runway},
		{name: "baseline rejected", tech: 1, strategy: 4, locNoul: 0.10, expectedTier: models.Rejected, reasonSub: "baseline Level 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile.EXPECT().GetCV().Return(models.Material{ID: "profile.cv", Text: "CV text"}, nil).Once()
			profile.EXPECT().GetPreferences().Return(models.Material{ID: "profile.search_preferences", Text: "Remote"}, nil).Once()

			client.EXPECT().SystemOne(t.Context(), mock.MatchedBy(func(req services.SystemOneRequest) bool {
				return req.State != "" && len(req.Questions) == 3
			})).Return(&services.SystemOneResponse{
				RawDebug: `{"raw":true}`,
				Answers: map[string]services.SystemOneAnswer{
					"technical_capability_score": {Type: services.SystemOneAnswerScore, Score: tc.tech, LegendCount: 5},
					"strategic_value_score":      {Type: services.SystemOneAnswerScore, Score: tc.strategy, LegendCount: 5},
					"location_prohibited":        {Type: services.SystemOneAnswerNoul, Noul: tc.locNoul},
				},
			}, nil).Once()

			matched, err := clf.Classify(t.Context(), job, profile)
			require.NoError(t, err)
			assert.Equal(t, uuid.Version(7), matched.ID.Version())
			assert.Equal(t, tc.expectedTier, matched.SuitabilityTier)
			assert.Equal(t, models.Pending, matched.PipelineStatus)
			require.NotNil(t, matched.Debug)
			assert.Equal(t, `{"raw":true}`, *matched.Debug)

			if tc.reasonSub != "" {
				require.NotNil(t, matched.RejectionReason)
				assert.Contains(t, *matched.RejectionReason, tc.reasonSub)
			} else {
				assert.Nil(t, matched.RejectionReason)
			}
		})
	}
}

func TestProfileClassifierSelectionAndContextBoundaries(t *testing.T) {
	log := logmocks.NewMockLogger(t)
	_, err := services.NewProfileClassifier(nil, log)
	require.ErrorIs(t, err, services.ErrNilTypeSafeClient)

	client := mocks.NewMockTypeSafeClient(t)
	_, err = services.NewProfileClassifier(client, nil)
	require.ErrorIs(t, err, services.ErrNilLogger)

	_, err = services.NewProfileClassifier(client, log, services.WithRejectBlockThreshold(1.5))
	require.ErrorIs(t, err, services.ErrInvalidThreshold)

	clf, err := services.NewProfileClassifier(client, log)
	require.NoError(t, err)

	profile := mocks.NewMockLegacyProfileSnapshot(t)
	_, err = clf.Classify(t.Context(), models.Job{ID: "no-match"}, profile)
	require.ErrorIs(t, err, services.ErrJobMissingMatch)

	matchID := uuid.New()
	secretDebug := "SECRET_MATCH_DEBUG"
	appDebug := "SECRET_APP_DEBUG"
	job := models.Job{
		ID:          "job-1",
		Description: "Build distributed Go services",
		Match:       &models.MatchedJob{ID: matchID, JobID: "job-1", Debug: &secretDebug},
		Application: &models.ApplicationPacket{Debug: &appDebug},
	}

	profile.EXPECT().FullDump().Return("<profile>FULL_XML</profile>").Once()
	profile.EXPECT().GetExperience().Return([]models.Material{{ID: "exp.1", Text: "Go experience"}, {ID: "exp.2", Text: "Old job"}}).Once()
	profile.EXPECT().GetProjects().Return([]models.Material{{ID: "profile.projects.project.dorker", Text: "Dorker project"}}).Once()
	profile.EXPECT().GetCoverLetterExamples().Return([]models.Material{{ID: "letter.1", Text: "Backend letter"}, {ID: "letter.2", Text: "Infra letter"}}).Once()
	profile.EXPECT().GetDossier().Return([]models.Material{{ID: "dossier.1", Text: "Dossier answer"}}).Once()
	profile.EXPECT().GetCoursework().Return([]models.Material{{ID: "course.1", Text: "Systems course"}}).Once()

	client.EXPECT().SystemOne(t.Context(), mock.MatchedBy(func(req services.SystemOneRequest) bool {
		return req.ExtraHeaders["TypeSafe-Danger-Zone-Long-Context"] == "true" &&
			len(req.Questions) == 6 &&
			req.Questions["cover_letter_selection"].Choice != nil &&
			req.State != ""
	})).RunAndReturn(func(_ context.Context, req services.SystemOneRequest) (*services.SystemOneResponse, error) {
		assert.Contains(t, req.State, "FULL_XML")
		assert.Contains(t, req.State, "Build distributed Go services")
		assert.NotContains(t, req.State, secretDebug)
		assert.NotContains(t, req.State, appDebug)

		return &services.SystemOneResponse{
			RawDebug: `{"classified":true}`,
			Answers: map[string]services.SystemOneAnswer{
				"exp.1":                           {Type: services.SystemOneAnswerNoul, Noul: 0.65},
				"exp.2":                           {Type: services.SystemOneAnswerNoul, Noul: 0.64},
				"profile.projects.project.dorker": {Type: services.SystemOneAnswerNoul, Noul: 0.10},
				"cover_letter_selection":          {Type: services.SystemOneAnswerChoice, Choice: "letter.2"},
				"dossier.1":                       {Type: services.SystemOneAnswerNoul, Noul: 0.90},
				"course.1":                        {Type: services.SystemOneAnswerNoul, Noul: 0.30},
			},
		}, nil
	}).Once()

	packet, err := clf.Classify(t.Context(), job, profile)
	require.NoError(t, err)
	assert.Equal(t, "job-1", packet.JobID)
	assert.Equal(t, matchID, packet.MatchID)
	assert.Equal(t, []models.Question{}, packet.Questions)
	assert.Equal(t, []models.Material{
		{ID: "letter.2", Text: "Infra letter"},
		{ID: "exp.1", Text: "Go experience"},
		{ID: "profile.projects.project.dorker", Text: "Dorker project"},
		{ID: "dossier.1", Text: "Dossier answer"},
	}, packet.Materials)
}
