//go:build integration

package repositories_test

import (
	"encoding/json"
	"sync"
	"testing"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newProfileIntegrationRepository(t *testing.T) *repositories.ProfileRepository {
	t.Helper()
	resetRepositoryTestDB(t)

	repo, err := repositories.NewProfileRepository(repositoryTestDB, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	return repo
}

func TestProfileIntegrationRoundTripsEveryField(t *testing.T) {
	repo := newProfileIntegrationRepository(t)
	resumeID := uuid.New()
	evidenceID := uuid.New()
	_, err := repositoryTestDB.ExecContext(t.Context(), `INSERT INTO users(id) VALUES (17)`)
	require.NoError(t, err)
	_, err = repositoryTestDB.ExecContext(t.Context(), `INSERT INTO evidence(id,user_id) VALUES ($1,17)`, evidenceID)
	require.NoError(t, err)

	expected := models.ProfileDetails{
		Name: profileTestPointer("Synthetic Candidate"), ProfileLinks: []string{"https://example.com/about"},
		FirstName: profileTestPointer("Synthetic"), LastName: profileTestPointer("Candidate"),
		PreferredName: profileTestPointer("Syn"), Email: profileTestPointer("candidate@example.com"),
		Phone: profileTestPointer("+380123456789"), ResidenceCountry: profileTestPointer("UA"),
		ResidenceRegion: profileTestPointer("Region"), ResidenceCity: profileTestPointer("City"),
		Timezone: profileTestPointer("Europe/Kyiv"), LinkedinURL: profileTestPointer("https://example.com/linkedin"),
		GithubURL: profileTestPointer("https://example.com/github"), PortfolioURL: profileTestPointer("https://example.com/portfolio"),
		DesiredRoleTitles: []string{"Engineer", "Developer"}, EmploymentTypes: []models.ProfileEmploymentType{models.ProfileEmploymentTypeContract},
		WorkArrangements: []models.WorkArrangement{models.WorkArrangementRemote}, PreferredWorkLocations: []string{"Europe"},
		WillingToRelocate: profileTestPointer(false), RelocationDestinations: []string{"GB"}, WillingToTravel: profileTestPointer(true),
		NoticePeriodDays: profileTestPointer(14), Availability: profileTestPointer(models.AvailabilityFromDate),
		EarliestStartDate: profileTestPointer("2020-02-29"), ProfessionalHeadline: profileTestPointer("Software engineer"),
		ProfessionalSummary: profileTestPointer("Synthetic profile summary."), Skills: []string{"Go", "PostgreSQL"},
		EmploymentHistory: []models.EmploymentEntry{{
			CareerEntry: models.CareerEntry{ID: uuid.New(), EvidenceIDs: []uuid.UUID{evidenceID}, StartMonth: profileTestPointer("2024-01")},
			Company:     profileTestPointer("Synthetic Company"), Title: profileTestPointer("Engineer"), Location: profileTestPointer("Remote"),
			EmploymentType: profileTestPointer(models.ProfileEmploymentTypeFullTime), IsCurrent: profileTestPointer(true),
		}},
		Education: []models.EducationEntry{{
			CareerEntry: models.CareerEntry{ID: uuid.New(), EvidenceIDs: []uuid.UUID{evidenceID}, StartMonth: profileTestPointer("2020-09"), EndMonth: profileTestPointer("2024-06")},
			Institution: profileTestPointer("Synthetic School"), Qualification: profileTestPointer("Degree"), FieldOfStudy: profileTestPointer("Software"),
		}},
		Languages: []models.LanguageEntry{{ID: uuid.New(), Language: profileTestPointer("English"), Proficiency: profileTestPointer(models.LanguageProficiencyFluent)}},
		WorkAuthorizations: []models.WorkAuthorization{{
			ID: uuid.New(), Country: "UA", AuthorizedAsEmployee: profileTestPointer(true),
			SponsorshipNeededNow: profileTestPointer(false), SponsorshipNeededLater: profileTestPointer(false), AvailableAsContractor: profileTestPointer(true),
		}},
		CompensationExpectations: []models.CompensationExpectation{{
			ID: uuid.New(), EmploymentType: profileTestPointer(models.ProfileEmploymentTypeContract), Currency: "USD",
			Minimum: profileTestPointer(25.5), Maximum: profileTestPointer(50.0), Period: models.CompensationPeriodHourly, Basis: models.CompensationBasisGross,
		}},
		Resumes: []models.ResumeEntry{{ID: resumeID, Label: "Backend", URL: "https://example.com/cv.pdf"}}, DefaultResumeID: &resumeID,
	}
	update := models.ProfileUpdate{
		Name: profileTestSupplied(expected.Name), ProfileLinks: profileTestSupplied(expected.ProfileLinks),
		FirstName: profileTestSupplied(expected.FirstName), LastName: profileTestSupplied(expected.LastName),
		PreferredName: profileTestSupplied(expected.PreferredName), Email: profileTestSupplied(expected.Email),
		Phone: profileTestSupplied(expected.Phone), ResidenceCountry: profileTestSupplied(expected.ResidenceCountry),
		ResidenceRegion: profileTestSupplied(expected.ResidenceRegion), ResidenceCity: profileTestSupplied(expected.ResidenceCity),
		Timezone: profileTestSupplied(expected.Timezone), LinkedinURL: profileTestSupplied(expected.LinkedinURL),
		GithubURL: profileTestSupplied(expected.GithubURL), PortfolioURL: profileTestSupplied(expected.PortfolioURL),
		DesiredRoleTitles: profileTestSupplied(expected.DesiredRoleTitles), EmploymentTypes: profileTestSupplied(expected.EmploymentTypes),
		WorkArrangements: profileTestSupplied(expected.WorkArrangements), PreferredWorkLocations: profileTestSupplied(expected.PreferredWorkLocations),
		WillingToRelocate: profileTestSupplied(expected.WillingToRelocate), RelocationDestinations: profileTestSupplied(expected.RelocationDestinations),
		WillingToTravel: profileTestSupplied(expected.WillingToTravel), NoticePeriodDays: profileTestSupplied(expected.NoticePeriodDays),
		Availability: profileTestSupplied(expected.Availability), EarliestStartDate: profileTestSupplied(expected.EarliestStartDate),
		ProfessionalHeadline: profileTestSupplied(expected.ProfessionalHeadline), ProfessionalSummary: profileTestSupplied(expected.ProfessionalSummary),
		Skills: profileTestSupplied(expected.Skills), EmploymentHistory: profileTestSupplied(expected.EmploymentHistory),
		Education: profileTestSupplied(expected.Education), Languages: profileTestSupplied(expected.Languages),
		WorkAuthorizations: profileTestSupplied(expected.WorkAuthorizations), CompensationExpectations: profileTestSupplied(expected.CompensationExpectations),
		Resumes: profileTestSupplied(expected.Resumes), DefaultResumeID: profileTestSupplied(expected.DefaultResumeID),
	}
	profile, err := repo.UpdateProfile(t.Context(), 17, update)
	require.NoError(t, err)
	assert.Equal(t, expected, profile.ProfileDetails)
	assert.False(t, profile.CreatedAt.IsZero())
	assert.False(t, profile.UpdatedAt.IsZero())

	read, err := repo.GetProfile(t.Context(), 17)
	require.NoError(t, err)
	assert.Equal(t, profile, read)

	patch, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
		FirstName: profileTestSupplied[*string](nil), Skills: profileTestSupplied([]string{"Rust"}),
	})
	require.NoError(t, err)

	expected.FirstName = nil
	expected.Skills = []string{"Rust"}
	assert.Equal(t, expected, patch.ProfileDetails)
	assert.Equal(t, profile.CreatedAt, patch.CreatedAt)
}

func TestProfileIntegrationBootstrapDefaultsAndIdentity(t *testing.T) {
	repo := newProfileIntegrationRepository(t)
	profile, err := repo.GetProfile(t.Context(), 17)
	require.NoError(t, err)
	assert.Equal(t, 17, profile.ID)
	assert.NotNil(t, profile.EmploymentHistory)
	assert.NotNil(t, profile.WorkArrangements)

	var count int
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &count, `SELECT count(*) FROM users WHERE id=17`))
	assert.Equal(t, 1, count)

	suppliedID := uuid.New()
	entries := []models.EducationEntry{
		{CareerEntry: models.CareerEntry{ID: suppliedID}, Institution: profileTestPointer("Saved")},
		{CareerEntry: models.CareerEntry{ID: uuid.Nil}, Institution: profileTestPointer("Zero identity")},
	}
	profile, err = repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{Education: profileTestSupplied(entries)})
	require.NoError(t, err)
	assert.Equal(t, suppliedID, profile.Education[0].ID)
	assert.Equal(t, uuid.Nil, profile.Education[1].ID, "even a zero UUID is preserved rather than regenerated")
	assert.Equal(t, uuid.Nil, entries[1].ID, "saves must not mutate the caller")
	assert.Nil(t, entries[0].EvidenceIDs, "normalization must not mutate the caller")
	assert.Equal(t, []uuid.UUID{}, profile.Education[0].EvidenceIDs)

	read, err := repo.GetProfile(t.Context(), 17)
	require.NoError(t, err)
	assert.Equal(t, profile.Education, read.Education)

	_, err = repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{Education: profileTestSupplied[[]models.EducationEntry](nil)})
	require.ErrorIs(t, err, repositories.ErrInvalidProfile)

	read, err = repo.GetProfile(t.Context(), 17)
	require.NoError(t, err)
	assert.Equal(t, profile, read, "a null collection must not change saved values or timestamps")

	profile, err = repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{Education: profileTestSupplied([]models.EducationEntry{})})
	require.NoError(t, err)
	assert.Equal(t, []models.EducationEntry{}, profile.Education)

	var raw string
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &raw, `SELECT education::text FROM users WHERE id=17`))
	assert.JSONEq(t, `[]`, raw)
}

func TestProfileIntegrationMergedValidationRollback(t *testing.T) {
	repo := newProfileIntegrationRepository(t)
	resumeID := uuid.New()
	initial, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
		Name:              profileTestSupplied(profileTestPointer("Keep")),
		Resumes:           profileTestSupplied([]models.ResumeEntry{{ID: resumeID, Label: "CV", URL: "https://example.com/cv"}}),
		DefaultResumeID:   profileTestSupplied(&resumeID),
		Availability:      profileTestSupplied(profileTestPointer(models.AvailabilityFromDate)),
		EarliestStartDate: profileTestSupplied(profileTestPointer("2030-01-01")),
		NoticePeriodDays:  profileTestSupplied(profileTestPointer(14)),
	})
	require.NoError(t, err)

	for _, update := range []models.ProfileUpdate{
		{Resumes: profileTestSupplied([]models.ResumeEntry{})},
		{EarliestStartDate: profileTestSupplied[*string](nil)},
		{Education: profileTestSupplied([]models.EducationEntry{
			{CareerEntry: models.CareerEntry{ID: resumeID}}, {CareerEntry: models.CareerEntry{ID: resumeID}},
		})},
	} {
		_, err = repo.UpdateProfile(t.Context(), 17, update)
		require.ErrorIs(t, err, repositories.ErrInvalidProfile)

		read, readErr := repo.GetProfile(t.Context(), 17)
		require.NoError(t, readErr)
		assert.Equal(t, initial, read, "invalid saves must preserve values and timestamps")
	}

	profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
		Availability: profileTestSupplied(profileTestPointer(models.AvailabilityImmediately)),
		Resumes:      profileTestSupplied([]models.ResumeEntry{}), DefaultResumeID: profileTestSupplied[*uuid.UUID](nil),
	})
	require.NoError(t, err)
	assert.Nil(t, profile.EarliestStartDate)
	assert.Nil(t, profile.DefaultResumeID)
	assert.Empty(t, profile.Resumes)
	assert.Equal(t, initial.NoticePeriodDays, profile.NoticePeriodDays)

	_, err = repo.UpdateProfile(t.Context(), 99, models.ProfileUpdate{})
	require.ErrorIs(t, err, repositories.ErrInvalidProfile)

	var count int
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &count, `SELECT count(*) FROM users WHERE id=99`))
	assert.Zero(t, count, "failed saves roll back owner bootstrap too")
}

func TestProfileIntegrationEvidenceOwnershipAndOrdinarySave(t *testing.T) {
	repo := newProfileIntegrationRepository(t)
	_, err := repositoryTestDB.ExecContext(t.Context(), `INSERT INTO users(id) VALUES (17),(18)`)
	require.NoError(t, err)

	ownedID, foreignID := uuid.New(), uuid.New()
	_, err = repositoryTestDB.ExecContext(t.Context(), `INSERT INTO evidence(id,user_id) VALUES ($1,17),($2,18)`, ownedID, foreignID)
	require.NoError(t, err)

	entryID := uuid.New()
	initial, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
		Education: profileTestSupplied([]models.EducationEntry{{CareerEntry: models.CareerEntry{ID: entryID, EvidenceIDs: []uuid.UUID{ownedID}}}}),
	})
	require.NoError(t, err)

	profile, err := repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{Name: profileTestSupplied(profileTestPointer("Changed"))})
	require.NoError(t, err)
	assert.Equal(t, initial.Education, profile.Education)

	for _, evidenceID := range []uuid.UUID{foreignID, uuid.New()} {
		_, err = repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{
			Education: profileTestSupplied([]models.EducationEntry{{CareerEntry: models.CareerEntry{ID: entryID, EvidenceIDs: []uuid.UUID{evidenceID}}}}),
		})
		require.ErrorIs(t, err, repositories.ErrProfileEvidenceNotFound)

		read, readErr := repo.GetProfile(t.Context(), 17)
		require.NoError(t, readErr)
		assert.Equal(t, profile, read)
	}

	// Simulate stale external JSON: an unrelated save must still revalidate links.
	entries := []models.EducationEntry{{CareerEntry: models.CareerEntry{ID: entryID, EvidenceIDs: []uuid.UUID{foreignID}}}}
	data, err := json.Marshal(entries)
	require.NoError(t, err)
	_, err = repositoryTestDB.ExecContext(t.Context(), `UPDATE users SET education=$1::jsonb WHERE id=17`, string(data))
	require.NoError(t, err)
	_, err = repo.UpdateProfile(t.Context(), 17, models.ProfileUpdate{Name: profileTestSupplied(profileTestPointer("Must not save"))})
	require.ErrorIs(t, err, repositories.ErrProfileEvidenceNotFound)

	var name string
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &name, `SELECT name FROM users WHERE id=17`))
	assert.Equal(t, "Changed", name)

	other, err := repo.GetProfile(t.Context(), 18)
	require.NoError(t, err)
	assert.Nil(t, other.Name)
	assert.Empty(t, other.Education)
}

func TestProfileIntegrationSerializesIndependentPatches(t *testing.T) {
	repo := newProfileIntegrationRepository(t)
	_, err := repo.GetProfile(t.Context(), 17)
	require.NoError(t, err)

	start := make(chan struct{})
	errors := make(chan error, 2)

	var workers sync.WaitGroup

	for _, update := range []models.ProfileUpdate{
		{FirstName: profileTestSupplied(profileTestPointer("First"))},
		{LastName: profileTestSupplied(profileTestPointer("Last"))},
	} {
		workers.Go(func() {
			<-start

			_, saveErr := repo.UpdateProfile(t.Context(), 17, update)
			errors <- saveErr
		})
	}

	close(start)
	workers.Wait()
	close(errors)

	for saveErr := range errors {
		require.NoError(t, saveErr)
	}

	profile, err := repo.GetProfile(t.Context(), 17)
	require.NoError(t, err)
	assert.Equal(t, profileTestPointer("First"), profile.FirstName)
	assert.Equal(t, profileTestPointer("Last"), profile.LastName)
}
