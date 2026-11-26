package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

const (
	DefaultJobMatchInterval = 7 * 24 * time.Hour
	DefaultJobMatchLimit    = 1000
)

// JobRepository persists jobs and retrieves hydrated jobs from PostgreSQL.
type JobRepository struct {
	db     *sqlx.DB
	logger logger.Logger
}

func NewJobRepository(db *sqlx.DB, cfg *Config, log logger.Logger) (*JobRepository, error) {
	if db == nil {
		return nil, ErrNilDB
	}

	if cfg == nil {
		return nil, ErrNilConfig
	}

	if log == nil {
		return nil, ErrNilLogger
	}

	return &JobRepository{db: db, logger: log}, nil
}

type jobRow struct {
	ID             string         `db:"id"`
	ATS            *string        `db:"ats_type"`
	URL            *string        `db:"url"`
	ApplyURL       *string        `db:"apply_url"`
	Title          string         `db:"title"`
	CompanyID      *int           `db:"company_id"`
	CompanyName    *string        `db:"company_name"`
	Location       *string        `db:"location"`
	EmploymentType *string        `db:"employment_type"`
	Description    *string        `db:"description"`
	Questions      pq.StringArray `db:"questions"`
	SalaryMin      *float64       `db:"salary_min"`
	SalaryMax      *float64       `db:"salary_max"`
	SalaryCurrency *string        `db:"salary_currency"`
	PostedAt       *time.Time     `db:"posted_at"`
	FetchedAt      *time.Time     `db:"fetched_at"`
}

func (row jobRow) ToDomain() models.Job {
	job := models.Job{
		ID: row.ID, Title: row.Title, Location: row.Location,
		EmploymentType: row.EmploymentType, Questions: []string{},
		SalaryMin: row.SalaryMin, SalaryMax: row.SalaryMax, SalaryCurrency: row.SalaryCurrency,
		ATS: row.ATS, URL: row.URL, ApplyURL: row.ApplyURL,
		PostedAt: row.PostedAt, FetchedAt: row.FetchedAt,
	}
	if row.CompanyID != nil && row.CompanyName != nil {
		job.Company = &models.Company{ID: *row.CompanyID, Name: *row.CompanyName}
	}

	if row.Description != nil {
		job.Description = *row.Description
	}

	job.Questions = append(job.Questions, row.Questions...)

	return job
}

func jobsToDomain(rows []jobRow) []models.Job {
	jobs := make([]models.Job, len(rows))
	for i, row := range rows {
		jobs[i] = row.ToDomain()
	}

	return jobs
}

const (
	listJobsCountQuery = `
		SELECT count(*)
		FROM jobs
		WHERE deleted_at IS NULL
	`

	listJobsQuery = `
		SELECT
			j.id,
			j.ats_type,
			j.url,
			j.apply_url,
			j.title,
			j.company_id,
			j.location,
			j.employment_type,
			j.description,
			j.questions,
			j.salary_min,
			j.salary_max,
			j.salary_currency,
			j.posted_at,
			j.fetched_at,
			c.name AS company_name
		FROM jobs AS j
		LEFT JOIN companies AS c ON c.id = j.company_id
		WHERE j.deleted_at IS NULL
		ORDER BY COALESCE(j.posted_at, j.fetched_at) DESC NULLS LAST, j.id
		LIMIT $1 OFFSET $2
	`
)

// ListJobs reads the count and page from the same read-only, repeatable-read snapshot.
func (r *JobRepository) ListJobs(ctx context.Context, limit, offset int) ([]models.Job, int, error) {
	tx, err := r.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		r.logger.ErrorContext(ctx, "begin job listing failed", "error", err)

		return nil, 0, fmt.Errorf("begin job listing: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var total int
	if err := tx.GetContext(ctx, &total, listJobsCountQuery); err != nil {
		r.logger.ErrorContext(ctx, "count jobs failed", "error", err)

		return nil, 0, fmt.Errorf("count jobs: %w", err)
	}

	rows := []jobRow{}
	if err := tx.SelectContext(ctx, &rows, listJobsQuery, limit, offset); err != nil {
		r.logger.ErrorContext(ctx, "list jobs failed", "limit", limit, "offset", offset, "error", err)

		return nil, 0, fmt.Errorf("list jobs: %w", err)
	}

	if err := tx.Commit(); err != nil {
		r.logger.ErrorContext(ctx, "commit job listing failed", "error", err)

		return nil, 0, fmt.Errorf("commit job listing: %w", err)
	}

	return jobsToDomain(rows), total, nil
}

const getJobByIDQuery = `
		SELECT
			j.id,
			j.ats_type,
			j.url,
			j.apply_url,
			j.title,
			j.company_id,
			j.location,
			j.employment_type,
			j.description,
			j.questions,
			j.salary_min,
			j.salary_max,
			j.salary_currency,
			j.posted_at,
			j.fetched_at,
			c.name AS company_name
		FROM jobs AS j
		LEFT JOIN companies AS c ON c.id = j.company_id
		WHERE j.id = $1
		  AND j.deleted_at IS NULL
	`

// GetJobByID returns (nil, nil) for missing or soft-deleted jobs, matching Python's None.
func (r *JobRepository) GetJobByID(ctx context.Context, jobID string) (*models.Job, error) {
	var row jobRow
	if err := r.db.GetContext(ctx, &row, getJobByIDQuery, jobID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}

		r.logger.ErrorContext(ctx, "get job by ID failed", "job_id", jobID, "error", err)

		return nil, fmt.Errorf("get job by ID: %w", err)
	}

	job := row.ToDomain()

	return &job, nil
}

const saveJobQuery = `
		WITH sentinel AS (
			INSERT INTO companies (id, ats, slug, name, url, is_active)
			VALUES (-1, 'external', 'external', 'Unknown', :sentinel_url, FALSE)
			ON CONFLICT (id) DO NOTHING
		), inserted AS (
			INSERT INTO jobs (
				id,
				ats_type,
				ats_id,
				url,
				apply_url,
				title,
				company_id,
				location,
				country_iso,
				region,
				employment_type,
				description,
				questions,
				salary_min,
				salary_max,
				salary_currency,
				is_normalized,
				posted_at,
				fetched_at
			) VALUES (
				:id,
				:ats_type,
				:ats_id,
				:url,
				:apply_url,
				:title,
				:company_id,
				:location,
				:country_iso,
				:region,
				:employment_type,
				:description,
				:questions,
				:salary_min,
				:salary_max,
				:salary_currency,
				:is_normalized,
				:posted_at,
				:fetched_at
			)
			RETURNING
				id,
				ats_type,
				url,
				apply_url,
				title,
				company_id,
				location,
				employment_type,
				description,
				questions,
				salary_min,
				salary_max,
				salary_currency,
				posted_at,
				fetched_at
		)
		SELECT
			j.id,
			j.ats_type,
			j.url,
			j.apply_url,
			j.title,
			j.company_id,
			j.location,
			j.employment_type,
			j.description,
			j.questions,
			j.salary_min,
			j.salary_max,
			j.salary_currency,
			j.posted_at,
			j.fetched_at,
			-- The companies join cannot see a sentinel inserted by the sibling CTE yet.
			COALESCE(c.name, CASE WHEN j.company_id = -1 THEN 'Unknown' END) AS company_name
		FROM inserted AS j
		LEFT JOIN companies AS c ON c.id = j.company_id
	`

func (r *JobRepository) SaveJob(ctx context.Context, job models.ScrapedJob) (*models.Job, error) {
	params := jobParamsFromDomain(job)
	params.SentinelURL = "https://example.com"

	boundQuery, args, err := r.db.BindNamed(saveJobQuery, params)
	if err != nil {
		r.logger.ErrorContext(ctx, "bind job parameters failed", "job_id", job.ID, "error", err)

		return nil, fmt.Errorf("bind job parameters: %w", err)
	}

	var row jobRow
	if err := r.db.GetContext(ctx, &row, boundQuery, args...); err != nil {
		r.logger.ErrorContext(ctx, "save job failed", "job_id", job.ID, "error", err)

		return nil, fmt.Errorf("save job: %w", err)
	}

	saved := row.ToDomain()

	return &saved, nil
}

type jobWriteParams struct {
	SentinelURL    string         `db:"sentinel_url"`
	ID             string         `db:"id"`
	ATS            string         `db:"ats_type"`
	ATSID          *string        `db:"ats_id"`
	URL            string         `db:"url"`
	ApplyURL       *string        `db:"apply_url"`
	Title          string         `db:"title"`
	CompanyID      int            `db:"company_id"`
	Location       *string        `db:"location"`
	CountryISO     *string        `db:"country_iso"`
	Region         *string        `db:"region"`
	EmploymentType string         `db:"employment_type"`
	Description    string         `db:"description"`
	Questions      pq.StringArray `db:"questions"`
	SalaryMin      *float64       `db:"salary_min"`
	SalaryMax      *float64       `db:"salary_max"`
	SalaryCurrency *string        `db:"salary_currency"`
	IsNormalized   bool           `db:"is_normalized"`
	PostedAt       *time.Time     `db:"posted_at"`
	FetchedAt      time.Time      `db:"fetched_at"`
}

func jobParamsFromDomain(job models.ScrapedJob) jobWriteParams {
	employmentType := "FULL_TIME"
	if job.EmploymentType != nil && *job.EmploymentType != "" {
		employmentType = *job.EmploymentType
	}

	description := ""
	if job.Description != nil {
		description = *job.Description
	}

	fetchedAt := time.Now().UTC()
	if job.FetchedAt != nil {
		fetchedAt = *job.FetchedAt
	}

	questions := job.Questions
	if questions == nil {
		questions = []string{}
	}

	return jobWriteParams{
		ID:             strings.ReplaceAll(job.ID, "\x00", ""),
		ATS:            strings.ReplaceAll(job.ATS, "\x00", ""),
		ATSID:          cleanJobString(job.ATSID),
		URL:            strings.ReplaceAll(job.URL, "\x00", ""),
		ApplyURL:       cleanJobString(job.ApplyURL),
		Title:          strings.ReplaceAll(job.Title, "\x00", ""),
		CompanyID:      job.CompanyID,
		Location:       cleanJobString(job.Location),
		CountryISO:     cleanJobString(job.CountryISO),
		Region:         cleanJobString(job.Region),
		EmploymentType: strings.ReplaceAll(employmentType, "\x00", ""),
		Description:    strings.ReplaceAll(description, "\x00", ""),
		Questions:      questions,
		SalaryMin:      job.SalaryMin,
		SalaryMax:      job.SalaryMax,
		SalaryCurrency: cleanJobString(job.SalaryCurrency),
		IsNormalized:   job.IsNormalized,
		PostedAt:       job.PostedAt,
		FetchedAt:      fetchedAt,
	}
}

func cleanJobString(value *string) *string {
	if value == nil {
		return nil
	}

	cleaned := strings.ReplaceAll(*value, "\x00", "")

	return &cleaned
}
