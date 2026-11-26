package repositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

var (
	ErrMatchNotFound      = errors.New("match not found")
	ErrEmptyReportMessage = errors.New("report message cannot be empty")
)

type MatchRepository struct {
	db     *sqlx.DB
	config *MatchesConfig
	logger logger.Logger
}

func NewMatchRepository(db *sqlx.DB, cfg *Config, log logger.Logger) (*MatchRepository, error) {
	if db == nil {
		return nil, ErrNilDB
	}

	if cfg == nil {
		return nil, ErrNilConfig
	}

	if log == nil {
		return nil, ErrNilLogger
	}

	return &MatchRepository{
		db:     db,
		config: &cfg.Matches,
		logger: log,
	}, nil
}

type matchRow struct {
	ID                       uuid.UUID  `db:"match_id"`
	JobID                    string     `db:"match_job_id"`
	TechnicalCapabilityScore float64    `db:"match_technical_capability_score"`
	StrategicValueScore      float64    `db:"match_strategic_value_score"`
	SuitabilityTier          string     `db:"match_suitability_tier"`
	PipelineStatus           string     `db:"match_pipeline_status"`
	CreatedAt                *time.Time `db:"match_created_at"`
	UpdatedAt                *time.Time `db:"match_updated_at"`
	JobSummary               *string    `db:"match_job_summary"`
	RejectionReason          *string    `db:"match_rejection_reason"`
	Debug                    []byte     `db:"match_debug"`
}

func (row matchRow) ToDomain() (models.MatchedJob, error) {
	analytics, err := matchAnalyticsFromStorage(row.JobSummary)
	if err != nil {
		return models.MatchedJob{}, fmt.Errorf("decode match %s analytics: %w", row.ID, err)
	}

	updatedAt := row.UpdatedAt
	if updatedAt == nil {
		updatedAt = row.CreatedAt
	}

	var debug *string

	if row.Debug != nil {
		value := string(row.Debug)
		debug = &value
	}

	return models.MatchedJob{
		ID: row.ID, JobID: row.JobID,
		TechnicalCapabilityScore: row.TechnicalCapabilityScore,
		StrategicValueScore:      row.StrategicValueScore,
		SuitabilityTier:          models.SuitabilityTier(row.SuitabilityTier),
		PipelineStatus:           models.PipelineStatus(row.PipelineStatus),
		CreatedAt:                row.CreatedAt, UpdatedAt: updatedAt,
		JobSummary: analytics, RejectionReason: row.RejectionReason, Debug: debug,
	}, nil
}

// Historical plain text is adapted on reads, without rewriting stored summaries.
//
//nolint:nilerr // JSON decoding failures intentionally fall back to historical plain text.
func matchAnalyticsFromStorage(value *string) (*models.JobAnalytics, error) {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil, nil
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*value), &fields); err != nil {
		return &models.JobAnalytics{Summary: *value}, nil
	}

	var summary string

	rawSummary, exists := fields["summary"]
	if !exists || string(rawSummary) == "null" || json.Unmarshal(rawSummary, &summary) != nil {
		return &models.JobAnalytics{Summary: *value}, nil
	}

	analytics := models.JobAnalytics{Summary: summary}
	for key, target := range map[string]*string{"pros": &analytics.Pros, "cons": &analytics.Cons} {
		raw, exists := fields[key]
		if !exists {
			continue
		}

		if string(raw) == "null" {
			return nil, fmt.Errorf("analytics %s must be a string", key)
		}

		if err := json.Unmarshal(raw, target); err != nil {
			return nil, fmt.Errorf("decode analytics %s: %w", key, err)
		}
	}

	return &analytics, nil
}

type matchedJobRow struct {
	jobRow
	matchRow
}

func (row matchedJobRow) ToDomain() (models.Job, error) {
	match, err := row.matchRow.ToDomain()
	if err != nil {
		return models.Job{}, err
	}

	job := row.jobRow.ToDomain()
	job.Match = &match

	return job, nil
}

func matchedJobsToDomain(rows []matchedJobRow) ([]models.Job, error) {
	jobs := make([]models.Job, len(rows))
	for i, row := range rows {
		job, err := row.ToDomain()
		if err != nil {
			return nil, err
		}

		jobs[i] = job
	}

	return jobs, nil
}

func (r *MatchRepository) minimumVersion() string {
	if r.config.MinAcceptedVersion != "" {
		return r.config.MinAcceptedVersion
	}

	return r.config.CurrentVersion
}

func matchTierArray(tiers []models.SuitabilityTier) pq.StringArray {
	if tiers == nil {
		return nil
	}

	values := make(pq.StringArray, len(tiers))
	for i, tier := range tiers {
		values[i] = string(tier)
	}

	return values
}

type matchWriteParams struct {
	ID                       uuid.UUID              `db:"id"`
	JobID                    string                 `db:"job_id"`
	TechnicalCapabilityScore float64                `db:"technical_capability_score"`
	StrategicValueScore      float64                `db:"strategic_value_score"`
	SuitabilityTier          models.SuitabilityTier `db:"suitability_tier"`
	JobSummary               *string                `db:"job_summary"`
	RejectionReason          *string                `db:"rejection_reason"`
	Debug                    *string                `db:"debug"`
	Model                    string                 `db:"model"`
	Version                  string                 `db:"version"`
	Iteration                int                    `db:"iteration"`
}

const saveMatchQuery = `
	INSERT INTO matches (
		id,
		job_id,
		technical_capability_score,
		strategic_value_score,
		suitability_tier,
		job_summary,
		rejection_reason,
		debug,
		model,
		version,
		iteration
	) VALUES (
		:id,
		:job_id,
		:technical_capability_score,
		:strategic_value_score,
		:suitability_tier,
		:job_summary,
		:rejection_reason,
		CAST(:debug AS jsonb),
		:model,
		:version,
		:iteration
	)
	RETURNING
		id AS match_id,
		job_id AS match_job_id,
		technical_capability_score AS match_technical_capability_score,
		strategic_value_score AS match_strategic_value_score,
		suitability_tier AS match_suitability_tier,
		pipeline_status AS match_pipeline_status,
		created_at AS match_created_at,
		updated_at AS match_updated_at,
		job_summary AS match_job_summary,
		rejection_reason AS match_rejection_reason,
		debug AS match_debug
`

// SaveMatch leaves pipeline status and timestamps to the database, as Python does.
func (r *MatchRepository) SaveMatch(ctx context.Context, match models.MatchedJob) (*models.MatchedJob, error) {
	var summary *string

	if match.JobSummary != nil {
		encoded, err := json.Marshal(match.JobSummary)
		if err != nil {
			r.logger.ErrorContext(ctx, "encode match summary failed", "match_id", match.ID, "error", err)

			return nil, fmt.Errorf("encode match summary: %w", err)
		}

		value := string(encoded)
		summary = &value
	}

	params := matchWriteParams{
		ID: match.ID, JobID: match.JobID,
		TechnicalCapabilityScore: match.TechnicalCapabilityScore,
		StrategicValueScore:      match.StrategicValueScore,
		SuitabilityTier:          match.SuitabilityTier, JobSummary: summary,
		RejectionReason: match.RejectionReason, Debug: match.Debug,
		Model: r.config.Model, Version: r.config.CurrentVersion, Iteration: r.config.Iteration,
	}

	query, args, err := r.db.BindNamed(saveMatchQuery, params)
	if err != nil {
		r.logger.ErrorContext(ctx, "bind match parameters failed", "match_id", match.ID, "error", err)

		return nil, fmt.Errorf("bind match: %w", err)
	}

	var row matchRow
	if err := r.db.GetContext(ctx, &row, query, args...); err != nil {
		r.logger.ErrorContext(ctx, "save match failed", "match_id", match.ID, "job_id", match.JobID, "error", err)

		return nil, fmt.Errorf("save match: %w", err)
	}

	saved, err := row.ToDomain()
	if err != nil {
		r.logger.ErrorContext(ctx, "map saved match failed", "match_id", match.ID, "error", err)

		return nil, err
	}

	return &saved, nil
}

const getMatchedJobsQuery = `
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
	WHERE NOT EXISTS (
		SELECT 1 FROM matches m
		WHERE m.job_id = j.id AND ltrim(m.version, 'v')::semver >= $1::semver
	)
	-- Exclude unwanted roles by title only, never description mentions.
	AND replace(j.title, '_', ' ') !~* '\m(lead|principal|staff|director|architect|manager|vp|head|executive)\M'
	AND replace(j.title, '_', ' ') !~* '\m(front[ -]?end|ui|ios|android|flutter|react[ -]+native|php|wordpress|magento|ruby[ -]+on[ -]+rails|network[ -]+engineer|angular|qa|sdet|support|sales|solutions?|test|testing|quality)\M'
	-- Require role relevance independently of a language mention.
	AND (
		replace(j.title, '_', ' ') ~* '\m(software|ai|ml|machine[ -]+learning|platform|infrastructure|cloud|devops|site[ -]+reliability|python|golang|go)[ -]+(engineer|developer|engineering[ -]+intern(ship)?|development[ -]+intern(ship)?)\M'
		OR replace(j.title, '_', ' ') ~* '\m(back[ -]?end|SRE)\M'
		OR (
			replace(j.title, '_', ' ') ~* '\m(engineer|developer)\M'
			AND j.searchable @@ to_tsquery('simple', 'backend | microservices | distributed <-> systems')
		)
	)
	-- Also require a target-stack signal.
	AND (
		j.searchable @@ to_tsquery('simple', 'python | lang_csharp | framework_dotnet | lang_cpp | lang_golang')
		OR j.title ~ '\mGo\M'
		OR j.description ~ '\mGo\M(\s*(1\.[0-9]+|developer|engineer|backend|microservices|concurrency|routine|routines|channel|channels|stack|code|programming|,|/|\mand\M|\mor\M))'
		OR j.description ~ '(?i)\m(experience with|knowledge of|proficien\w+ in|proficient with|hands-on with|strong)\s+Go\M'
		OR (j.title || ' ' || j.description) ~* '(\m(python|golang)\M|\mC#|\mC\+\+|\.NET\M|\mASP\.NET\M|\mdotnet\M)'
	)
	-- Location remains a candidate signal, not a hiring-restriction decision.
	AND (
		j.location ILIKE ANY (ARRAY['%Ukraine%', '%Europe%', '%Remote%', '%EMEA%', '%Worldwide%', '%Global%', '%віддалено%', '%Київ%'])
		OR j.location ~* '\mKy(iv|ev)\M'
	)
	AND COALESCE(j.posted_at, j.fetched_at) >= (NOW() - ($2::interval))
	AND j.is_normalized = TRUE
	AND j.deleted_at IS NULL
	AND (TRIM(j.description) != '')
	ORDER BY
		ts_rank_cd(j.searchable, websearch_to_tsquery('simple',
			'lang_golang OR python OR lang_csharp OR framework_dotnet OR lang_cpp OR backend OR "software engineer" OR "software developer"')) DESC,
		COALESCE(j.posted_at, j.fetched_at) DESC,
		j.id
	LIMIT $3`

// GetMatchedJobs uses an explicit interval and limit; DefaultJobMatch* match the Python defaults.
func (r *MatchRepository) GetMatchedJobs(ctx context.Context, timeInterval time.Duration, limit int) ([]models.Job, error) {
	// PostgreSQL parses a unit-qualified interval, not Go's duration syntax (e.g. 168h0m0s).
	interval := strconv.FormatFloat(timeInterval.Seconds(), 'f', 9, 64) + " seconds"

	rows := []jobRow{}
	if err := r.db.SelectContext(ctx, &rows, getMatchedJobsQuery, r.minimumVersion(), interval, limit); err != nil {
		r.logger.ErrorContext(ctx, "get matched jobs failed", "interval", interval, "limit", limit, "error", err)

		return nil, fmt.Errorf("get matched jobs: %w", err)
	}

	return jobsToDomain(rows), nil
}

const getPendingSummaryMatchIDsQuery = `
	SELECT m.id
	FROM matches AS m
	JOIN jobs AS j ON j.id = m.job_id
	WHERE m.suitability_tier <> 'REJECTED'
	  AND (m.job_summary IS NULL OR btrim(m.job_summary) = '')
	  AND ltrim(m.version, 'v')::semver >= $1::semver
	  AND j.deleted_at IS NULL
	ORDER BY m.id
	LIMIT $2
`

func (r *MatchRepository) GetPendingSummaryMatchIDs(ctx context.Context, limit int) ([]uuid.UUID, error) {
	ids := []uuid.UUID{}
	if err := r.db.SelectContext(ctx, &ids, getPendingSummaryMatchIDsQuery, r.minimumVersion(), limit); err != nil {
		r.logger.ErrorContext(ctx, "get pending summary match IDs failed", "limit", limit, "error", err)

		return nil, fmt.Errorf("get pending summary match IDs: %w", err)
	}

	return ids, nil
}

const reportMatchQuery = `
	UPDATE matches AS m
	SET reported = TRUE, report_message = $1, updated_at = CURRENT_TIMESTAMP
	WHERE m.id = $2
	  AND EXISTS (
		SELECT 1 FROM jobs AS j WHERE j.id = m.job_id AND j.deleted_at IS NULL
	  )
`

func (r *MatchRepository) ReportMatch(ctx context.Context, matchID uuid.UUID, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return ErrEmptyReportMessage
	}

	result, err := r.db.ExecContext(ctx, reportMatchQuery, message, matchID)
	if err != nil {
		r.logger.ErrorContext(ctx, "report match failed", "match_id", matchID, "error", err)

		return fmt.Errorf("report match: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		r.logger.ErrorContext(ctx, "read report match affected rows failed", "match_id", matchID, "error", err)

		return fmt.Errorf("report match affected rows: %w", err)
	}

	if affected == 0 {
		return ErrMatchNotFound
	}

	return nil
}

const updateSummaryQuery = `
	UPDATE matches SET job_summary = $2 WHERE id = $1
`

// UpdateSummary deliberately retains Python's silent missing-target behavior.
func (r *MatchRepository) UpdateSummary(ctx context.Context, matchID uuid.UUID, summary models.JobAnalytics) error {
	encoded, err := json.Marshal(summary)
	if err != nil {
		r.logger.ErrorContext(ctx, "encode match summary failed", "match_id", matchID, "error", err)

		return fmt.Errorf("encode match summary: %w", err)
	}

	if _, err := r.db.ExecContext(ctx, updateSummaryQuery, matchID, string(encoded)); err != nil {
		r.logger.ErrorContext(ctx, "update match summary failed", "match_id", matchID, "error", err)

		return fmt.Errorf("update match summary: %w", err)
	}

	return nil
}

const updatePipelineStatusQuery = `
	UPDATE matches AS m
	SET pipeline_status = $2, updated_at = CURRENT_TIMESTAMP
	WHERE m.id = $1
	  AND EXISTS (
		SELECT 1 FROM jobs AS j WHERE j.id = m.job_id AND j.deleted_at IS NULL
	  )
	RETURNING m.id
`

func (r *MatchRepository) UpdatePipelineStatus(ctx context.Context, matchID uuid.UUID, status models.PipelineStatus) error {
	var id uuid.UUID
	if err := r.db.GetContext(ctx, &id, updatePipelineStatusQuery, matchID, status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMatchNotFound
		}

		r.logger.ErrorContext(ctx, "update match pipeline status failed", "match_id", matchID, "error", err)

		return fmt.Errorf("update match pipeline status: %w", err)
	}

	return nil
}

const getMatchDebugQuery = `
	SELECT m.debug
	FROM matches AS m
	JOIN jobs AS j ON j.id = m.job_id
	WHERE m.id = $1 AND j.deleted_at IS NULL
`

func (r *MatchRepository) GetMatchDebug(ctx context.Context, matchID uuid.UUID) (*string, error) {
	var debug []byte
	if err := r.db.GetContext(ctx, &debug, getMatchDebugQuery, matchID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMatchNotFound
		}

		r.logger.ErrorContext(ctx, "get match debug failed", "match_id", matchID, "error", err)

		return nil, fmt.Errorf("get match debug: %w", err)
	}

	if debug == nil {
		return nil, nil
	}

	value := string(debug)

	return &value, nil
}

const getJobByMatchIDQuery = `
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
		c.name AS company_name,
		m.id AS match_id,
		m.job_id AS match_job_id,
		m.technical_capability_score AS match_technical_capability_score,
		m.strategic_value_score AS match_strategic_value_score,
		m.suitability_tier AS match_suitability_tier,
		m.pipeline_status AS match_pipeline_status,
		m.created_at AS match_created_at,
		m.updated_at AS match_updated_at,
		m.job_summary AS match_job_summary,
		m.rejection_reason AS match_rejection_reason,
		m.debug AS match_debug
	FROM matches AS m
	JOIN jobs AS j ON j.id = m.job_id
	LEFT JOIN companies AS c ON c.id = j.company_id
	WHERE m.id = $1 AND j.deleted_at IS NULL
`

func (r *MatchRepository) GetJobByMatchID(ctx context.Context, matchID uuid.UUID) (*models.Job, error) {
	var row matchedJobRow
	if err := r.db.GetContext(ctx, &row, getJobByMatchIDQuery, matchID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}

		r.logger.ErrorContext(ctx, "get job by match ID failed", "match_id", matchID, "error", err)

		return nil, fmt.Errorf("get job by match ID: %w", err)
	}

	job, err := row.ToDomain()
	if err != nil {
		r.logger.ErrorContext(ctx, "map job by match ID failed", "match_id", matchID, "error", err)

		return nil, err
	}

	return &job, nil
}

const getLatestMatchByJobIDQuery = `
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
		c.name AS company_name,
		m.id AS match_id,
		m.job_id AS match_job_id,
		m.technical_capability_score AS match_technical_capability_score,
		m.strategic_value_score AS match_strategic_value_score,
		m.suitability_tier AS match_suitability_tier,
		m.pipeline_status AS match_pipeline_status,
		m.created_at AS match_created_at,
		m.updated_at AS match_updated_at,
		m.job_summary AS match_job_summary,
		m.rejection_reason AS match_rejection_reason,
		m.debug AS match_debug
	FROM matches AS m
	JOIN jobs AS j ON j.id = m.job_id
	LEFT JOIN companies AS c ON c.id = j.company_id
	WHERE m.job_id = $1 AND j.deleted_at IS NULL
	ORDER BY m.iteration DESC, m.created_at DESC, m.id DESC
	LIMIT 1
`

// Direct detail reads intentionally do not apply the compatibility version floor.
func (r *MatchRepository) GetLatestMatchByJobID(ctx context.Context, jobID string) (*models.Job, error) {
	var row matchedJobRow
	if err := r.db.GetContext(ctx, &row, getLatestMatchByJobIDQuery, jobID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}

		r.logger.ErrorContext(ctx, "get latest match by job ID failed", "job_id", jobID, "error", err)

		return nil, fmt.Errorf("get latest match by job ID: %w", err)
	}

	job, err := row.ToDomain()
	if err != nil {
		r.logger.ErrorContext(ctx, "map latest match by job ID failed", "job_id", jobID, "error", err)

		return nil, err
	}

	return &job, nil
}

const getMatchedJobQuery = `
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
		c.name AS company_name,
		m.id AS match_id,
		m.job_id AS match_job_id,
		m.technical_capability_score AS match_technical_capability_score,
		m.strategic_value_score AS match_strategic_value_score,
		m.suitability_tier AS match_suitability_tier,
		m.pipeline_status AS match_pipeline_status,
		m.created_at AS match_created_at,
		m.updated_at AS match_updated_at,
		m.job_summary AS match_job_summary,
		m.rejection_reason AS match_rejection_reason,
		m.debug AS match_debug
	FROM matches AS m
	JOIN jobs AS j ON j.id = m.job_id
	LEFT JOIN companies AS c ON c.id = j.company_id
	WHERE j.deleted_at IS NULL
	  AND m.pipeline_status = 'PENDING'
	  AND ltrim(m.version, 'v')::semver >= $1::semver
	  AND m.suitability_tier = ANY($2)
	ORDER BY CASE m.suitability_tier
		WHEN 'SUITABLE' THEN 1 WHEN 'RUNWAY' THEN 2 WHEN 'STRETCH' THEN 3 ELSE 4 END,
		c.tier, COALESCE(j.posted_at, j.fetched_at) DESC
	LIMIT 1 OFFSET $3
`

// GetMatchedJob preserves legacy tier/company/date navigation, not latest-per-job selection.
func (r *MatchRepository) GetMatchedJob(ctx context.Context, tiers []models.SuitabilityTier, offset int) (*models.Job, error) {
	var row matchedJobRow
	if err := r.db.GetContext(ctx, &row, getMatchedJobQuery, r.minimumVersion(), matchTierArray(tiers), offset); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}

		r.logger.ErrorContext(ctx, "get matched job failed", "offset", offset, "error", err)

		return nil, fmt.Errorf("get matched job: %w", err)
	}

	job, err := row.ToDomain()
	if err != nil {
		r.logger.ErrorContext(ctx, "map matched job failed", "offset", offset, "error", err)

		return nil, err
	}

	return &job, nil
}

const appendQuestionQuery = `
	UPDATE jobs
	SET questions = array_append(COALESCE(questions, '{}'::text[]), $2)
	WHERE id = (SELECT job_id FROM matches WHERE id = $1)
`

// AppendQuestion intentionally does not reject missing matches or soft-deleted jobs.
func (r *MatchRepository) AppendQuestion(ctx context.Context, matchID uuid.UUID, question string) error {
	if _, err := r.db.ExecContext(ctx, appendQuestionQuery, matchID, question); err != nil {
		r.logger.ErrorContext(ctx, "append match question failed", "match_id", matchID, "error", err)

		return fmt.Errorf("append match question: %w", err)
	}

	return nil
}

const getMatchesStatsQuery = `
	WITH ranked AS (
		SELECT
			m.suitability_tier,
			m.pipeline_status,
			row_number() OVER (
				PARTITION BY m.job_id ORDER BY m.iteration DESC, m.created_at DESC, m.id DESC
			) AS rn
		FROM matches AS m
		JOIN jobs AS j ON j.id = m.job_id
		WHERE ltrim(m.version, 'v')::semver >= $1::semver AND j.deleted_at IS NULL
	)
	SELECT suitability_tier, count(*) AS total
	FROM ranked
	WHERE rn = 1 AND ($2::text[] IS NULL OR pipeline_status::text = ANY($2))
	GROUP BY suitability_tier
`

func (r *MatchRepository) GetMatchesStats(ctx context.Context, pipelineStatuses []string) (models.MatchCounts, error) {
	var rows []struct {
		Tier  string `db:"suitability_tier"`
		Total int    `db:"total"`
	}
	if err := r.db.SelectContext(ctx, &rows, getMatchesStatsQuery, r.minimumVersion(), pq.StringArray(pipelineStatuses)); err != nil {
		r.logger.ErrorContext(ctx, "get matches stats failed", "error", err)

		return models.MatchCounts{}, fmt.Errorf("get matches stats: %w", err)
	}

	var counts models.MatchCounts

	for _, row := range rows {
		switch models.SuitabilityTier(row.Tier) {
		case models.Suitable:
			counts.Suitable = row.Total
		case models.Runway:
			counts.Runway = row.Total
		case models.Stretch:
			counts.Stretch = row.Total
		case models.Rejected:
			counts.Rejected = row.Total
		}
	}

	return counts, nil
}

const (
	getMatchesCountQuery = `
		WITH ranked AS (
			SELECT
				m.suitability_tier,
				m.pipeline_status,
				row_number() OVER (
					PARTITION BY m.job_id ORDER BY m.iteration DESC, m.created_at DESC, m.id DESC
				) AS rn
			FROM matches AS m
			JOIN jobs AS j ON j.id = m.job_id
			WHERE ltrim(m.version, 'v')::semver >= $1::semver AND j.deleted_at IS NULL
		)
		SELECT count(*)
		FROM ranked
		WHERE rn = 1
		  AND ($2::text[] IS NULL OR suitability_tier = ANY($2))
		  AND ($3::text[] IS NULL OR pipeline_status::text = ANY($3))
	`
	getMatchesQuery = `
		WITH ranked AS (
			SELECT
				m.id,
				m.job_id,
				m.technical_capability_score,
				m.strategic_value_score,
				m.suitability_tier,
				m.pipeline_status,
				m.created_at,
				m.updated_at,
				m.job_summary,
				m.rejection_reason,
				m.debug,
				row_number() OVER (
					PARTITION BY m.job_id ORDER BY m.iteration DESC, m.created_at DESC, m.id DESC
				) AS rn
			FROM matches AS m
			JOIN jobs AS j ON j.id = m.job_id
			WHERE ltrim(m.version, 'v')::semver >= $1::semver AND j.deleted_at IS NULL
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
			c.name AS company_name,
			m.id AS match_id,
			m.job_id AS match_job_id,
			m.technical_capability_score AS match_technical_capability_score,
			m.strategic_value_score AS match_strategic_value_score,
			m.suitability_tier AS match_suitability_tier,
			m.pipeline_status AS match_pipeline_status,
			m.created_at AS match_created_at,
			m.updated_at AS match_updated_at,
			m.job_summary AS match_job_summary,
			m.rejection_reason AS match_rejection_reason,
			m.debug AS match_debug
		FROM ranked AS m
		JOIN jobs AS j ON j.id = m.job_id
		LEFT JOIN companies AS c ON c.id = j.company_id
		-- Filter after ranking so an older match cannot replace a filtered latest match.
		WHERE m.rn = 1
		  AND ($2::text[] IS NULL OR m.suitability_tier = ANY($2))
		  AND ($3::text[] IS NULL OR m.pipeline_status::text = ANY($3))
		ORDER BY m.created_at DESC, m.id DESC
		LIMIT $4 OFFSET $5
	`
)

//nolint:dupl // Repository conventions require operation-local binding, execution, and transaction ownership.
func (r *MatchRepository) GetMatches(ctx context.Context, tiers []models.SuitabilityTier, statuses []string, limit, offset int) ([]models.Job, int, error) {
	tx, err := r.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		r.logger.ErrorContext(ctx, "begin matches listing failed", "error", err)

		return nil, 0, fmt.Errorf("begin matches listing: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	version, tierValues, statusValues := r.minimumVersion(), matchTierArray(tiers), pq.StringArray(statuses)

	var total int
	if err := tx.GetContext(ctx, &total, getMatchesCountQuery, version, tierValues, statusValues); err != nil {
		r.logger.ErrorContext(ctx, "count matches failed", "error", err)

		return nil, 0, fmt.Errorf("count matches: %w", err)
	}

	rows := []matchedJobRow{}
	if err := tx.SelectContext(ctx, &rows, getMatchesQuery, version, tierValues, statusValues, limit, offset); err != nil {
		r.logger.ErrorContext(ctx, "list matches failed", "limit", limit, "offset", offset, "error", err)

		return nil, 0, fmt.Errorf("list matches: %w", err)
	}

	if err := tx.Commit(); err != nil {
		r.logger.ErrorContext(ctx, "commit matches listing failed", "error", err)

		return nil, 0, fmt.Errorf("commit matches listing: %w", err)
	}

	jobs, err := matchedJobsToDomain(rows)
	if err != nil {
		r.logger.ErrorContext(ctx, "map listed matches failed", "error", err)

		return nil, 0, err
	}

	return jobs, total, nil
}

const (
	getApplicationMatchesCountQuery = `
		WITH ranked AS (
			SELECT
				m.id,
				m.suitability_tier,
				m.pipeline_status,
				row_number() OVER (
					PARTITION BY m.job_id ORDER BY m.iteration DESC, m.created_at DESC, m.id DESC
				) AS rn
			FROM matches AS m
			JOIN jobs AS j ON j.id = m.job_id
			WHERE ltrim(m.version, 'v')::semver >= $1::semver AND j.deleted_at IS NULL
		)
		SELECT count(*)
		FROM ranked AS m
		WHERE m.rn = 1
		  AND ($2::text[] IS NULL OR m.suitability_tier = ANY($2))
		  AND ($3::text[] IS NULL OR m.pipeline_status::text = ANY($3))
		  AND (
			(m.pipeline_status = 'PENDING' AND EXISTS (
				SELECT 1 FROM applications AS a WHERE a.match_id = m.id AND a.deleted_at IS NULL
			))
			OR m.pipeline_status IN (
				'APPLIED', 'INTERVIEWING', 'OFFER', 'GHOSTED', 'REJECTED_EARLY', 'REJECTED_LATE', 'DECLINED'
			)
		  )
	`
	getApplicationMatchesQuery = `
		WITH ranked AS (
			SELECT
				m.id,
				m.job_id,
				m.technical_capability_score,
				m.strategic_value_score,
				m.suitability_tier,
				m.pipeline_status,
				m.created_at,
				m.updated_at,
				m.job_summary,
				m.rejection_reason,
				m.debug,
				row_number() OVER (
					PARTITION BY m.job_id ORDER BY m.iteration DESC, m.created_at DESC, m.id DESC
				) AS rn
			FROM matches AS m
			JOIN jobs AS j ON j.id = m.job_id
			WHERE ltrim(m.version, 'v')::semver >= $1::semver AND j.deleted_at IS NULL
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
			c.name AS company_name,
			m.id AS match_id,
			m.job_id AS match_job_id,
			m.technical_capability_score AS match_technical_capability_score,
			m.strategic_value_score AS match_strategic_value_score,
			m.suitability_tier AS match_suitability_tier,
			m.pipeline_status AS match_pipeline_status,
			m.created_at AS match_created_at,
			m.updated_at AS match_updated_at,
			m.job_summary AS match_job_summary,
			m.rejection_reason AS match_rejection_reason,
			m.debug AS match_debug
		FROM ranked AS m
		JOIN jobs AS j ON j.id = m.job_id
		LEFT JOIN companies AS c ON c.id = j.company_id
		-- Both user filters and application eligibility apply only to the latest match.
		WHERE m.rn = 1
		  AND ($2::text[] IS NULL OR m.suitability_tier = ANY($2))
		  AND ($3::text[] IS NULL OR m.pipeline_status::text = ANY($3))
		  AND (
			(m.pipeline_status = 'PENDING' AND EXISTS (
				SELECT 1 FROM applications AS a WHERE a.match_id = m.id AND a.deleted_at IS NULL
			))
			OR m.pipeline_status IN (
				'APPLIED', 'INTERVIEWING', 'OFFER', 'GHOSTED', 'REJECTED_EARLY', 'REJECTED_LATE', 'DECLINED'
			)
		  )
		ORDER BY m.updated_at DESC, m.created_at DESC, m.id DESC
		LIMIT $4 OFFSET $5
	`
)

//nolint:dupl // Repository conventions require operation-local binding, execution, and transaction ownership.
func (r *MatchRepository) GetApplicationMatches(ctx context.Context, tiers []models.SuitabilityTier, statuses []string, limit, offset int) ([]models.Job, int, error) {
	tx, err := r.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		r.logger.ErrorContext(ctx, "begin application matches listing failed", "error", err)

		return nil, 0, fmt.Errorf("begin application matches listing: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	version, tierValues, statusValues := r.minimumVersion(), matchTierArray(tiers), pq.StringArray(statuses)

	var total int
	if err := tx.GetContext(ctx, &total, getApplicationMatchesCountQuery, version, tierValues, statusValues); err != nil {
		r.logger.ErrorContext(ctx, "count application matches failed", "error", err)

		return nil, 0, fmt.Errorf("count application matches: %w", err)
	}

	rows := []matchedJobRow{}
	if err := tx.SelectContext(ctx, &rows, getApplicationMatchesQuery, version, tierValues, statusValues, limit, offset); err != nil {
		r.logger.ErrorContext(ctx, "list application matches failed", "limit", limit, "offset", offset, "error", err)

		return nil, 0, fmt.Errorf("list application matches: %w", err)
	}

	if err := tx.Commit(); err != nil {
		r.logger.ErrorContext(ctx, "commit application matches listing failed", "error", err)

		return nil, 0, fmt.Errorf("commit application matches listing: %w", err)
	}

	jobs, err := matchedJobsToDomain(rows)
	if err != nil {
		r.logger.ErrorContext(ctx, "map listed application matches failed", "error", err)

		return nil, 0, err
	}

	return jobs, total, nil
}
