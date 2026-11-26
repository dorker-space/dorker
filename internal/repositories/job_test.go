package repositories_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newJobMock(t *testing.T) (*sqlx.DB, sqlmock.Sqlmock) {
	t.Helper()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	t.Cleanup(func() {
		assert.NoError(t, mock.ExpectationsWereMet())
		mock.ExpectClose()
		assert.NoError(t, db.Close())
	})

	return sqlx.NewDb(db, "postgres"), mock
}

func TestNewJobRepository(t *testing.T) {
	db, _ := newJobMock(t)
	cfg := &repositories.Config{}

	for _, tt := range []struct {
		name string
		db   *sqlx.DB
		cfg  *repositories.Config
		want error
	}{
		{name: "nil database", cfg: cfg, want: repositories.ErrNilDB},
		{name: "nil config", db: db, want: repositories.ErrNilConfig},
		{name: "both nil", want: repositories.ErrNilDB},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, err := repositories.NewJobRepository(tt.db, tt.cfg, repositoryLogger(t))
			require.ErrorIs(t, err, tt.want)
			assert.Nil(t, repo)
		})
	}

	repo, err := repositories.NewJobRepository(db, cfg, repositoryLogger(t))
	require.NoError(t, err)
	assert.NotNil(t, repo)
}

func TestGetJobByIDHydratesNullableFields(t *testing.T) {
	db, mock := newJobMock(t)
	repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	mock.ExpectQuery("SELECT .*j.id.*").WithArgs("job-1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "title", "company_id", "company_name", "description", "questions"}).
			AddRow("job-1", "Engineer", 7, "Example", nil, nil),
	)

	job, err := repo.GetJobByID(t.Context(), "job-1")
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, &models.Company{ID: 7, Name: "Example"}, job.Company)
	assert.Empty(t, job.Description)
	assert.Equal(t, []string{}, job.Questions)
	assert.Nil(t, job.Location)
}

func TestGetJobByIDMissingCompanyAndJob(t *testing.T) {
	db, mock := newJobMock(t)
	repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	mock.ExpectQuery("SELECT .*j.id.*").WithArgs("orphan").WillReturnRows(
		sqlmock.NewRows([]string{"id", "title", "company_id", "company_name", "questions"}).
			AddRow("orphan", "Engineer", 7, nil, `{"Question, with comma","Quote \"here\""}`),
	)

	job, err := repo.GetJobByID(t.Context(), "orphan")
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Nil(t, job.Company)
	assert.Equal(t, []string{"Question, with comma", `Quote "here"`}, job.Questions)

	mock.ExpectQuery("SELECT .*j.id.*").WithArgs("missing").WillReturnError(sql.ErrNoRows)

	job, err = repo.GetJobByID(t.Context(), "missing")
	require.NoError(t, err)
	assert.Nil(t, job)
}

func TestGetJobByIDPropagatesReadErrors(t *testing.T) {
	for _, stage := range []string{"query", "scan", "rows"} {
		t.Run(stage, func(t *testing.T) {
			db, mock := newJobMock(t)
			repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
			require.NoError(t, err)

			failure := errors.New("read failed")
			expected := mock.ExpectQuery("SELECT .*j.id.*").WithArgs("job-1")

			switch stage {
			case "query":
				expected.WillReturnError(failure)
			case "scan":
				expected.WillReturnRows(sqlmock.NewRows([]string{"id", "title"}).AddRow("job-1", nil))
			case "rows":
				expected.WillReturnRows(sqlmock.NewRows([]string{"id", "title"}).
					AddRow("job-1", "Engineer").RowError(0, failure))
			}

			job, err := repo.GetJobByID(t.Context(), "job-1")
			require.Error(t, err)
			assert.Nil(t, job)

			if stage != "scan" {
				require.ErrorIs(t, err, failure)
			}
		})
	}
}

func TestListJobsCommitsSnapshot(t *testing.T) {
	db, mock := newJobMock(t)
	repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT count\(\*\) FROM jobs WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(5))
	mock.ExpectQuery("SELECT .*j.id.*").WithArgs(2, 8).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title"}))
	mock.ExpectCommit()

	jobs, total, err := repo.ListJobs(t.Context(), 2, 8)
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	assert.Equal(t, []models.Job{}, jobs)
}

func TestListJobsHydratesPage(t *testing.T) {
	db, mock := newJobMock(t)
	repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT count\(\*\) FROM jobs WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery("SELECT .*j.id.*").WithArgs(1, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "company_id", "company_name", "description", "questions"}).
			AddRow("job-1", "Engineer", 7, "Example", nil, nil))
	mock.ExpectCommit()

	jobs, total, err := repo.ListJobs(t.Context(), 1, 1)
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	require.Len(t, jobs, 1)
	assert.Equal(t, "job-1", jobs[0].ID)
	assert.Equal(t, &models.Company{ID: 7, Name: "Example"}, jobs[0].Company)
	assert.Empty(t, jobs[0].Description)
	assert.Equal(t, []string{}, jobs[0].Questions)
}

func TestListJobsRollsBackOnRowsError(t *testing.T) {
	db, mock := newJobMock(t)
	repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	failure := errors.New("page iteration failed")

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT count\(\*\) FROM jobs`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery("SELECT .*j.id.*").WithArgs(2, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title"}).
			AddRow("first", "Engineer").AddRow("second", "Engineer").RowError(1, failure))
	mock.ExpectRollback()

	jobs, total, err := repo.ListJobs(t.Context(), 2, 0)
	require.ErrorIs(t, err, failure)
	assert.Nil(t, jobs)
	assert.Zero(t, total)
}

func TestListJobsRollsBackOnFailure(t *testing.T) {
	for _, stage := range []string{"begin", "count", "page", "commit"} {
		t.Run(stage, func(t *testing.T) {
			db, mock := newJobMock(t)
			repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
			require.NoError(t, err)

			failure := errors.New("database failure")

			switch stage {
			case "begin":
				mock.ExpectBegin().WillReturnError(failure)
			case "count":
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT count\(\*\) FROM jobs`).WillReturnError(failure)
				mock.ExpectRollback()
			case "page":
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT count\(\*\) FROM jobs`).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
				mock.ExpectQuery("SELECT .*j.id.*").WithArgs(1, 0).WillReturnError(failure)
				mock.ExpectRollback()
			case "commit":
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT count\(\*\) FROM jobs`).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
				mock.ExpectQuery("SELECT .*j.id.*").WithArgs(1, 0).
					WillReturnRows(sqlmock.NewRows([]string{"id", "title"}))
				mock.ExpectCommit().WillReturnError(failure)
			}

			jobs, total, err := repo.ListJobs(t.Context(), 1, 0)
			require.ErrorIs(t, err, failure)
			assert.Nil(t, jobs)
			assert.Zero(t, total)
		})
	}
}

func TestJobRepositoryCanceledContext(t *testing.T) {
	db, _ := newJobMock(t)
	repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = repo.GetJobByID(ctx, "job")
	require.ErrorIs(t, err, context.Canceled)
}

func jobTestPtr[T any](value T) *T {
	return &value
}

func TestSaveJobBindsNamedParameters(t *testing.T) {
	db, mock := newJobMock(t)
	repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	fetchedAt := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	postedAt := fetchedAt.Add(-time.Hour)
	input := models.ScrapedJob{
		ID: "job\x00id", ATS: "custom\x00", ATSID: jobTestPtr("ats\x00id"),
		URL: "https://example.com/\x00job", ApplyURL: jobTestPtr("https://example.com/\x00apply"),
		Title: "Software\x00 Engineer", CompanyID: 7, Location: jobTestPtr("Remote\x00"),
		CountryISO: jobTestPtr("U\x00A"), Region: jobTestPtr("Ky\x00iv"),
		EmploymentType: jobTestPtr("CON\x00TRACT"), Description: jobTestPtr("Build\x00 services"),
		Questions: []string{"Why Go?", "Comma, quote \" and backslash \\"},
		SalaryMin: jobTestPtr(50000.5), SalaryMax: jobTestPtr(90000.0), SalaryCurrency: jobTestPtr("U\x00SD"),
		IsNormalized: true, PostedAt: &postedAt, FetchedAt: &fetchedAt,
	}
	questions, err := pq.Array(input.Questions).Value()
	require.NoError(t, err)

	mock.ExpectQuery("WITH sentinel AS").WithArgs(
		"https://example.com",
		"jobid", "custom", "atsid", "https://example.com/job", "https://example.com/apply",
		"Software Engineer", 7, "Remote", "UA", "Kyiv", "CONTRACT", "Build services", questions,
		50000.5, 90000.0, "USD", true, postedAt, fetchedAt,
	).WillReturnRows(sqlmock.NewRows([]string{
		"id", "title", "company_id", "company_name", "description", "questions", "employment_type",
		"salary_min", "salary_max", "salary_currency", "posted_at", "fetched_at",
	}).AddRow(
		"jobid", "Software Engineer", 7, "Example", "Build services", questions, "CONTRACT",
		50000.5, 90000.0, "USD", postedAt, fetchedAt,
	))

	saved, err := repo.SaveJob(t.Context(), input)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, "jobid", saved.ID)
	assert.Equal(t, "Software Engineer", saved.Title)
	assert.Equal(t, &models.Company{ID: 7, Name: "Example"}, saved.Company)
	assert.Equal(t, input.Questions, saved.Questions)
	assert.Equal(t, jobTestPtr("CONTRACT"), saved.EmploymentType)
	assert.Equal(t, input.SalaryMin, saved.SalaryMin)
	assert.Equal(t, input.SalaryMax, saved.SalaryMax)
	assert.Equal(t, jobTestPtr("USD"), saved.SalaryCurrency)
	assert.Equal(t, &postedAt, saved.PostedAt)
	assert.Equal(t, &fetchedAt, saved.FetchedAt)
	assert.Equal(t, "job\x00id", input.ID)
	assert.Equal(t, "Software\x00 Engineer", input.Title)
	assert.Equal(t, "Remote\x00", *input.Location)
	assert.Equal(t, "CON\x00TRACT", *input.EmploymentType)
	assert.Equal(t, "Build\x00 services", *input.Description)
	assert.Equal(t, "U\x00SD", *input.SalaryCurrency)
}

type jobFetchTime struct {
	notBefore time.Time
}

func (expected jobFetchTime) Match(value driver.Value) bool {
	actual, ok := value.(time.Time)

	return ok && actual.Location() == time.UTC && !actual.Before(expected.notBefore) && !actual.After(time.Now())
}

func TestSaveJobBindsDefaults(t *testing.T) {
	for _, tt := range []struct {
		name           string
		employmentType *string
	}{
		{name: "nil employment type"},
		{name: "empty employment type", employmentType: jobTestPtr("")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, mock := newJobMock(t)
			repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
			require.NoError(t, err)

			input := models.ScrapedJob{
				ID: "defaults", ATS: "custom", ATSID: jobTestPtr("defaults"),
				URL: "https://example.com/job", Title: "Engineer", CompanyID: -1,
				EmploymentType: tt.employmentType,
			}

			mock.ExpectQuery("WITH sentinel AS").WithArgs(
				"https://example.com",
				"defaults", "custom", "defaults", "https://example.com/job", nil,
				"Engineer", -1, nil, nil, nil, "FULL_TIME", "", "{}", nil, nil, nil,
				false, nil, jobFetchTime{notBefore: time.Now()},
			).WillReturnRows(sqlmock.NewRows([]string{"id", "title", "description", "questions"}).
				AddRow("defaults", "Engineer", "", "{}"))

			saved, err := repo.SaveJob(t.Context(), input)
			require.NoError(t, err)
			require.NotNil(t, saved)
			assert.Equal(t, []string{}, saved.Questions)
			assert.Empty(t, saved.Description)
			assert.Nil(t, input.FetchedAt)
			assert.Nil(t, input.Questions)
		})
	}
}

func TestSaveJobPropagatesQueryError(t *testing.T) {
	db, mock := newJobMock(t)
	repo, err := repositories.NewJobRepository(db, &repositories.Config{}, repositoryLogger(t))
	require.NoError(t, err)

	failure := errors.New("insert failed")
	mock.ExpectQuery("WITH sentinel AS").WillReturnError(failure)

	saved, err := repo.SaveJob(t.Context(), models.ScrapedJob{})
	require.ErrorIs(t, err, failure)
	assert.Nil(t, saved)
}
