//go:build integration

package repositories_test

import (
	"testing"
	"time"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func integrationJobRepo(t *testing.T) *repositories.JobRepository {
	t.Helper()

	resetRepositoryTestDB(t)

	repo, err := repositories.NewJobRepository(repositoryTestDB, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	return repo
}

func sampleScrapedJob(id string) models.ScrapedJob {
	return models.ScrapedJob{
		ID: id, ATS: "custom", ATSID: jobTestPtr(id), URL: "https://example.com/jobs/" + id,
		Title: "Software Engineer", CompanyID: -1, Location: jobTestPtr("Remote, Europe"),
		Description: jobTestPtr("Build Python backend microservices."), IsNormalized: true,
		FetchedAt: jobTestPtr(time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)),
	}
}

func TestSaveJobRoundTripIntegration(t *testing.T) {
	repo := integrationJobRepo(t)
	input := sampleScrapedJob("roundtrip")
	input.Title = "Software\x00 Engineer"
	input.Location = jobTestPtr("Remote\x00, Europe")
	input.CountryISO = jobTestPtr("UA")
	input.Region = jobTestPtr("Kyiv")
	input.ApplyURL = jobTestPtr("https://example.com/\x00apply")
	input.Questions = []string{"Why Go?", "Comma, quote \" and backslash \\"}
	input.SalaryMin, input.SalaryMax, input.SalaryCurrency = jobTestPtr(50000.5), jobTestPtr(90000.0), jobTestPtr("USD")
	input.PostedAt = jobTestPtr(input.FetchedAt.Add(-time.Hour))

	saved, err := repo.SaveJob(t.Context(), input)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, &models.Company{ID: -1, Name: "Unknown"}, saved.Company)
	assert.Equal(t, "Software Engineer", saved.Title)
	assert.Equal(t, jobTestPtr("Remote, Europe"), saved.Location)
	assert.Equal(t, jobTestPtr("https://example.com/apply"), saved.ApplyURL)
	assert.Equal(t, jobTestPtr("FULL_TIME"), saved.EmploymentType)
	assert.Equal(t, input.Questions, saved.Questions)
	assert.Equal(t, input.SalaryMin, saved.SalaryMin)
	assert.Equal(t, input.SalaryMax, saved.SalaryMax)
	assert.Equal(t, input.SalaryCurrency, saved.SalaryCurrency)
	require.NotNil(t, saved.PostedAt)
	require.NotNil(t, saved.FetchedAt)
	assert.True(t, saved.PostedAt.Equal(*input.PostedAt))
	assert.True(t, saved.FetchedAt.Equal(*input.FetchedAt))
	assert.Equal(t, "Software\x00 Engineer", input.Title)
	assert.Equal(t, jobTestPtr("Remote\x00, Europe"), input.Location)

	fetched, err := repo.GetJobByID(t.Context(), input.ID)
	require.NoError(t, err)
	assert.Equal(t, saved, fetched)

	var persisted struct {
		CountryISO   string `db:"country_iso"`
		Region       string `db:"region"`
		ATSID        string `db:"ats_id"`
		IsNormalized bool   `db:"is_normalized"`
	}
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &persisted,
		`SELECT country_iso, region, ats_id, is_normalized FROM jobs WHERE id = $1`, input.ID))
	assert.Equal(t, "UA", persisted.CountryISO)
	assert.Equal(t, "Kyiv", persisted.Region)
	assert.Equal(t, input.ID, persisted.ATSID)
	assert.True(t, persisted.IsNormalized)
}

func TestSaveJobDefaultsAndErrorsIntegration(t *testing.T) {
	repo := integrationJobRepo(t)
	input := sampleScrapedJob("defaults")
	input.FetchedAt, input.Description, input.Location = nil, nil, nil
	input.EmploymentType = jobTestPtr("")
	before := time.Now().Add(-time.Second)

	saved, err := repo.SaveJob(t.Context(), input)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, []string{}, saved.Questions)
	assert.Empty(t, saved.Description)
	assert.Nil(t, saved.Location)
	require.NotNil(t, saved.FetchedAt)
	assert.True(t, saved.FetchedAt.After(before))
	assert.Equal(t, jobTestPtr("FULL_TIME"), saved.EmploymentType)
	assert.Nil(t, input.FetchedAt)

	_, err = repo.SaveJob(t.Context(), input)

	var pgErr *pq.Error
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "23505", pgErr.SQLState())

	input.ID, input.CompanyID = "bad-company", 999
	_, err = repo.SaveJob(t.Context(), input)
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "23503", pgErr.SQLState())

	missing, err := repo.GetJobByID(t.Context(), input.ID)
	require.NoError(t, err)
	assert.Nil(t, missing)

	_, err = repositoryTestDB.ExecContext(t.Context(), `INSERT INTO companies (id, ats, slug, name) VALUES (7, 'custom', 'example', 'Example')`)
	require.NoError(t, err)

	input.ID, input.CompanyID, input.EmploymentType = "known-company", 7, jobTestPtr("CONTRACT")
	saved, err = repo.SaveJob(t.Context(), input)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, &models.Company{ID: 7, Name: "Example"}, saved.Company)
	assert.Equal(t, jobTestPtr("CONTRACT"), saved.EmploymentType)
}

func TestListAndSoftDeleteJobsIntegration(t *testing.T) {
	repo := integrationJobRepo(t)
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, id := range []string{"b", "a", "older", "deleted"} {
		input := sampleScrapedJob(id)

		input.FetchedAt = &now
		if id == "older" {
			input.PostedAt = jobTestPtr(now.Add(-24 * time.Hour))
		}

		_, err := repo.SaveJob(t.Context(), input)
		require.NoError(t, err)
	}

	_, err := repositoryTestDB.ExecContext(t.Context(), `UPDATE jobs SET deleted_at = NOW() WHERE id = 'deleted'`)
	require.NoError(t, err)

	jobs, total, err := repo.ListJobs(t.Context(), 2, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	require.Len(t, jobs, 2)
	assert.Equal(t, "a", jobs[0].ID)
	assert.Equal(t, "b", jobs[1].ID)

	jobs, total, err = repo.ListJobs(t.Context(), 2, 2)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	require.Len(t, jobs, 1)
	assert.Equal(t, "older", jobs[0].ID)

	jobs, total, err = repo.ListJobs(t.Context(), 2, 99)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Equal(t, []models.Job{}, jobs)

	for _, id := range []string{"deleted", "missing"} {
		job, err := repo.GetJobByID(t.Context(), id)
		require.NoError(t, err)
		assert.Nil(t, job)
	}
}
