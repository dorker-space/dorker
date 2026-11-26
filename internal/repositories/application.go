package repositories

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

var (
	ErrNilApplicationPacket       = errors.New("application packet cannot be nil")
	ErrApplicationPacketNotFound  = errors.New("application not found")
	ErrNoApplicationPacketChanges = errors.New("no application changes supplied")
	ErrNullApplicationQuestions   = errors.New("application questions cannot be null")
)

const DefaultPendingApplicationPacketLimit = 1

// ApplicationPacketRepository persists path-based material snapshots, not evidence UUID references.
type ApplicationPacketRepository struct {
	db     *sqlx.DB
	config *ApplicationsConfig
	logger logger.Logger
}

func NewApplicationPacketRepository(db *sqlx.DB, cfg *Config, log logger.Logger) (*ApplicationPacketRepository, error) {
	if db == nil {
		return nil, ErrNilDB
	}

	if cfg == nil {
		return nil, ErrNilConfig
	}

	if log == nil {
		return nil, ErrNilLogger
	}

	return &ApplicationPacketRepository{db: db, config: &cfg.Applications, logger: log}, nil
}

type applicationRow struct {
	ID                int        `db:"application_id"`
	JobID             string     `db:"application_job_id"`
	MatchID           uuid.UUID  `db:"application_match_id"`
	Summary           *string    `db:"application_summary"`
	CoverLetter       *string    `db:"application_cover_letter"`
	Questions         []byte     `db:"application_questions"`
	MaterialsSnapshot []byte     `db:"application_materials_snapshot"`
	Debug             *string    `db:"application_debug"`
	CreatedAt         *time.Time `db:"application_created_at"`
	UpdatedAt         *time.Time `db:"application_updated_at"`
}

func (row applicationRow) ToDomain() (models.ApplicationPacket, error) {
	questions, err := applicationQuestionsFromStorage(row.Questions)
	if err != nil {
		return models.ApplicationPacket{}, fmt.Errorf("decode application questions: %w", err)
	}

	materials, err := applicationMaterialsFromStorage(row.MaterialsSnapshot)
	if err != nil {
		return models.ApplicationPacket{}, fmt.Errorf("decode application materials snapshot: %w", err)
	}

	return models.ApplicationPacket{
		ID: row.ID, JobID: row.JobID, MatchID: row.MatchID,
		Summary: row.Summary, CoverLetter: row.CoverLetter,
		Questions: questions, Materials: materials, Debug: row.Debug,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

func applicationQuestionsFromStorage(data []byte) ([]models.Question, error) {
	items := []json.RawMessage{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, err
		}

		// Python's empty-list fallback precedes decoding, so JSON null is not SQL NULL.
		if items == nil {
			return nil, errors.New("application questions cannot be JSON null")
		}
	}

	questions := make([]models.Question, 0, len(items))
	for _, item := range items {
		question, err := applicationQuestionFromStorage(item)
		if err != nil {
			return nil, err
		}

		questions = append(questions, question)
	}

	return questions, nil
}

func applicationQuestionFromStorage(data json.RawMessage) (models.Question, error) {
	var text string
	if err := json.Unmarshal(data, &text); err == nil && !bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		// Historical questions may be plain text or JSON objects encoded inside a string.
		if !json.Valid([]byte(text)) || len(bytes.TrimSpace([]byte(text))) == 0 || bytes.TrimSpace([]byte(text))[0] != '{' {
			return models.Question{Question: text}, nil
		}

		data = json.RawMessage(text)
	}

	var stored struct {
		Question *string         `json:"question"`
		Answer   json.RawMessage `json:"answer"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return models.Question{}, err
	}

	if stored.Question == nil || len(stored.Answer) == 0 {
		return models.Question{}, errors.New("question requires question text and an answer field")
	}

	var answer *string
	if err := json.Unmarshal(stored.Answer, &answer); err != nil {
		return models.Question{}, err
	}

	return models.Question{Question: *stored.Question, Answer: answer}, nil
}

func applicationMaterialsFromStorage(data []byte) ([]models.Material, error) {
	items := []json.RawMessage{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, err
		}

		// Preserve the source decoder's rejection of JSON null, unlike SQL NULL.
		if items == nil {
			return nil, errors.New("application materials snapshot cannot be JSON null")
		}
	}

	materials := make([]models.Material, 0, len(items))
	for _, item := range items {
		material, err := applicationMaterialFromStorage(item)
		if err != nil {
			return nil, err
		}

		materials = append(materials, material)
	}

	return materials, nil
}

func applicationMaterialFromStorage(data json.RawMessage) (models.Material, error) {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		data = json.RawMessage(text)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return models.Material{}, err
	}

	if fields == nil {
		return models.Material{}, errors.New("material must be an object")
	}

	id, ok := fields["id"]
	if !ok {
		id = fields["path"]
	}

	material := models.Material{}

	if len(id) > 0 {
		if bytes.Equal(bytes.TrimSpace(id), []byte("null")) {
			return models.Material{}, errors.New("material ID cannot be null")
		}

		if err := json.Unmarshal(id, &material.ID); err != nil {
			return models.Material{}, err
		}
	}

	if value, ok := fields["text"]; ok {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return models.Material{}, errors.New("material text cannot be null")
		}

		if err := json.Unmarshal(value, &material.Text); err != nil {
			return models.Material{}, err
		}
	}

	return material, nil
}

type applicationWriteParams struct {
	JobID             string    `db:"job_id"`
	MatchID           uuid.UUID `db:"match_id"`
	MaterialsSnapshot string    `db:"materials_snapshot"`
	Summary           *string   `db:"summary"`
	CoverLetter       *string   `db:"cover_letter"`
	Questions         string    `db:"questions"`
	Debug             *string   `db:"debug"`
	Version           string    `db:"version"`
	Iteration         int       `db:"iteration"`
}

func applicationParamsFromDomain(packet *models.ApplicationPacket, cfg *ApplicationsConfig) (applicationWriteParams, error) {
	materials := packet.Materials
	if materials == nil {
		materials = []models.Material{}
	}

	questions := packet.Questions
	if questions == nil {
		questions = []models.Question{}
	}

	encodedMaterials, err := json.Marshal(materials)
	if err != nil {
		return applicationWriteParams{}, fmt.Errorf("encode application materials: %w", err)
	}

	encodedQuestions, err := json.Marshal(questions)
	if err != nil {
		return applicationWriteParams{}, fmt.Errorf("encode application questions: %w", err)
	}

	return applicationWriteParams{
		JobID: packet.JobID, MatchID: packet.MatchID,
		MaterialsSnapshot: string(encodedMaterials), Summary: packet.Summary,
		CoverLetter: packet.CoverLetter, Questions: string(encodedQuestions), Debug: packet.Debug,
		Version: cfg.CurrentVersion, Iteration: cfg.Iteration,
	}, nil
}

const saveApplicationPacketQuery = `
	INSERT INTO applications (
		job_id,
		match_id,
		materials_snapshot,
		summary,
		cover_letter,
		questions,
		debug,
		version,
		iteration
	)
	SELECT
		:job_id,
		:match_id,
		CAST(:materials_snapshot AS jsonb),
		:summary,
		:cover_letter,
		CAST(:questions AS jsonb),
		CAST(:debug AS jsonb),
		:version,
		:iteration
	WHERE EXISTS (
		SELECT 1
		FROM matches AS m
		JOIN jobs AS j ON j.id = m.job_id
		WHERE m.id = :match_id AND j.id = :job_id AND j.deleted_at IS NULL
	)
	RETURNING
		id AS application_id,
		job_id AS application_job_id,
		match_id AS application_match_id,
		summary AS application_summary,
		cover_letter AS application_cover_letter,
		questions AS application_questions,
		materials_snapshot AS application_materials_snapshot,
		debug AS application_debug,
		created_at AS application_created_at,
		updated_at AS application_updated_at
`

// SavePacket assigns input identity/timestamps only after the persisted row maps successfully.
func (r *ApplicationPacketRepository) SavePacket(ctx context.Context, packet *models.ApplicationPacket) (*models.ApplicationPacket, error) {
	if packet == nil {
		return nil, ErrNilApplicationPacket
	}

	params, err := applicationParamsFromDomain(packet, r.config)
	if err != nil {
		r.logger.ErrorContext(ctx, "encode application packet failed", "match_id", packet.MatchID, "error", err)

		return nil, err
	}

	query, args, err := sqlx.Named(saveApplicationPacketQuery, params)
	if err != nil {
		r.logger.ErrorContext(ctx, "bind application packet failed", "match_id", packet.MatchID, "error", err)

		return nil, fmt.Errorf("bind application packet: %w", err)
	}

	var row applicationRow
	if err := r.db.GetContext(ctx, &row, r.db.Rebind(query), args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMatchNotFound
		}

		r.logger.ErrorContext(ctx, "save application packet failed", "match_id", packet.MatchID, "error", err)

		return nil, fmt.Errorf("save application packet: %w", err)
	}

	saved, err := row.ToDomain()
	if err != nil {
		r.logger.ErrorContext(ctx, "map saved application packet failed", "match_id", packet.MatchID, "error", err)

		return nil, err
	}

	packet.ID, packet.CreatedAt, packet.UpdatedAt = saved.ID, saved.CreatedAt, saved.UpdatedAt

	return &saved, nil
}

const getApplicationPacketByIDQuery = `
	SELECT
		a.id AS application_id,
		a.job_id AS application_job_id,
		a.match_id AS application_match_id,
		a.summary AS application_summary,
		a.cover_letter AS application_cover_letter,
		a.questions AS application_questions,
		a.materials_snapshot AS application_materials_snapshot,
		a.debug AS application_debug,
		a.created_at AS application_created_at,
		a.updated_at AS application_updated_at
	FROM applications AS a
	JOIN jobs AS j ON j.id = a.job_id
	WHERE a.id = $1 AND a.deleted_at IS NULL AND j.deleted_at IS NULL
`

func (r *ApplicationPacketRepository) GetPacketByID(ctx context.Context, packetID int) (*models.ApplicationPacket, error) {
	var row applicationRow
	if err := r.db.GetContext(ctx, &row, getApplicationPacketByIDQuery, packetID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}

		r.logger.ErrorContext(ctx, "get application packet failed", "application_id", packetID, "error", err)

		return nil, fmt.Errorf("get application packet: %w", err)
	}

	packet, err := row.ToDomain()
	if err != nil {
		r.logger.ErrorContext(ctx, "map application packet failed", "application_id", packetID, "error", err)

		return nil, err
	}

	return &packet, nil
}

const (
	listApplicationPacketsParentQuery = `
		SELECT EXISTS (
			SELECT 1
			FROM matches AS m
			JOIN jobs AS j ON j.id = m.job_id
			WHERE m.id = $1 AND j.deleted_at IS NULL
		)
	`
	listApplicationPacketsCountQuery = `
		SELECT count(*)
		FROM applications
		WHERE match_id = $1 AND deleted_at IS NULL
	`
	listApplicationPacketsQuery = `
		SELECT
			a.id AS application_id,
			a.job_id AS application_job_id,
			a.match_id AS application_match_id,
			a.summary AS application_summary,
			a.cover_letter AS application_cover_letter,
			a.questions AS application_questions,
			a.materials_snapshot AS application_materials_snapshot,
			a.debug AS application_debug,
			a.created_at AS application_created_at,
			a.updated_at AS application_updated_at
		FROM applications AS a
		WHERE a.match_id = $1 AND a.deleted_at IS NULL
		ORDER BY a.created_at DESC, a.id DESC
		LIMIT $2 OFFSET $3
	`
)

// ListPackets validates the parent, counts, and pages in one repeatable-read snapshot.
func (r *ApplicationPacketRepository) ListPackets(ctx context.Context, matchID uuid.UUID, limit, offset int) ([]models.ApplicationPacket, int, error) {
	tx, err := r.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		r.logger.ErrorContext(ctx, "begin application packet listing failed", "match_id", matchID, "error", err)

		return nil, 0, fmt.Errorf("begin application packet listing: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var exists bool
	if err := tx.GetContext(ctx, &exists, listApplicationPacketsParentQuery, matchID); err != nil {
		r.logger.ErrorContext(ctx, "check application match failed", "match_id", matchID, "error", err)

		return nil, 0, fmt.Errorf("check application match: %w", err)
	}

	if !exists {
		return nil, 0, ErrMatchNotFound
	}

	var total int
	if err := tx.GetContext(ctx, &total, listApplicationPacketsCountQuery, matchID); err != nil {
		r.logger.ErrorContext(ctx, "count application packets failed", "match_id", matchID, "error", err)

		return nil, 0, fmt.Errorf("count application packets: %w", err)
	}

	rows := []applicationRow{}
	if err := tx.SelectContext(ctx, &rows, listApplicationPacketsQuery, matchID, limit, offset); err != nil {
		r.logger.ErrorContext(ctx, "list application packets failed", "match_id", matchID, "error", err)

		return nil, 0, fmt.Errorf("list application packets: %w", err)
	}

	if err := tx.Commit(); err != nil {
		r.logger.ErrorContext(ctx, "commit application packet listing failed", "match_id", matchID, "error", err)

		return nil, 0, fmt.Errorf("commit application packet listing: %w", err)
	}

	packets := make([]models.ApplicationPacket, 0, len(rows))
	for _, row := range rows {
		packet, err := row.ToDomain()
		if err != nil {
			r.logger.ErrorContext(ctx, "map listed application packet failed", "match_id", matchID, "error", err)

			return nil, 0, err
		}

		packets = append(packets, packet)
	}

	return packets, total, nil
}

type applicationPendingRow struct {
	matchedJobRow
	applicationRow
}

const getPendingApplicationPacketsQuery = `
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
		m.debug AS match_debug,
		a.id AS application_id,
		a.job_id AS application_job_id,
		a.match_id AS application_match_id,
		a.summary AS application_summary,
		a.cover_letter AS application_cover_letter,
		a.questions AS application_questions,
		a.materials_snapshot AS application_materials_snapshot,
		a.debug AS application_debug,
		a.created_at AS application_created_at,
		a.updated_at AS application_updated_at
	FROM applications AS a
	JOIN jobs AS j ON j.id = a.job_id
	JOIN matches AS m ON m.id = a.match_id
	LEFT JOIN companies AS c ON c.id = j.company_id
	WHERE a.updated_at IS NULL AND j.deleted_at IS NULL AND a.deleted_at IS NULL
	LIMIT $1
`

// GetPendingPackets does not claim work or filter by runtime version, matching the production worker.
func (r *ApplicationPacketRepository) GetPendingPackets(ctx context.Context, limit int) ([]models.Job, error) {
	rows := []applicationPendingRow{}
	if err := r.db.SelectContext(ctx, &rows, getPendingApplicationPacketsQuery, limit); err != nil {
		r.logger.ErrorContext(ctx, "get pending application packets failed", "limit", limit, "error", err)

		return nil, fmt.Errorf("get pending application packets: %w", err)
	}

	jobs := make([]models.Job, 0, len(rows))
	for _, row := range rows {
		job, err := row.matchedJobRow.ToDomain()
		if err != nil {
			r.logger.ErrorContext(ctx, "map application job failed", "error", err)

			return nil, fmt.Errorf("map application job: %w", err)
		}

		packet, err := row.applicationRow.ToDomain()
		if err != nil {
			r.logger.ErrorContext(ctx, "map pending application packet failed", "error", err)

			return nil, err
		}

		job.Application = &packet
		jobs = append(jobs, job)
	}

	return jobs, nil
}

type applicationUpdateParams struct {
	ID             int     `db:"id"`
	SetCoverLetter bool    `db:"set_cover_letter"`
	CoverLetter    *string `db:"cover_letter"`
	SetQuestions   bool    `db:"set_questions"`
	Questions      *string `db:"questions"`
	SetDebug       bool    `db:"set_debug"`
	Debug          *string `db:"debug"`
}

func applicationParamsFromUpdate(packetID int, update models.ApplicationPacketUpdate) (applicationUpdateParams, error) {
	if !update.CoverLetter.Set && !update.Questions.Set && !update.Debug.Set {
		return applicationUpdateParams{}, ErrNoApplicationPacketChanges
	}

	params := applicationUpdateParams{
		ID: packetID, SetCoverLetter: update.CoverLetter.Set,
		SetQuestions: update.Questions.Set, SetDebug: update.Debug.Set,
	}
	if update.CoverLetter.Set {
		params.CoverLetter = update.CoverLetter.Value
	}

	if update.Debug.Set {
		params.Debug = update.Debug.Value
	}

	if update.Questions.Set {
		if update.Questions.Value == nil {
			return applicationUpdateParams{}, ErrNullApplicationQuestions
		}

		encoded, err := json.Marshal(update.Questions.Value)
		if err != nil {
			return applicationUpdateParams{}, fmt.Errorf("encode application questions: %w", err)
		}

		text := string(encoded)
		params.Questions = &text
	}

	return params, nil
}

const updateApplicationPacketQuery = `
	UPDATE applications AS a
	SET
		cover_letter = CASE WHEN :set_cover_letter THEN CAST(:cover_letter AS text) ELSE a.cover_letter END,
		questions = CASE WHEN :set_questions THEN CAST(:questions AS jsonb) ELSE a.questions END,
		debug = CASE WHEN :set_debug
			THEN COALESCE(a.debug, CAST('{}' AS jsonb)) || COALESCE(CAST(:debug AS jsonb), CAST('{}' AS jsonb))
			ELSE a.debug END,
		updated_at = CURRENT_TIMESTAMP
	WHERE a.id = :id AND a.deleted_at IS NULL
		AND EXISTS (SELECT 1 FROM jobs AS j WHERE j.id = a.job_id AND j.deleted_at IS NULL)
	RETURNING
		a.id AS application_id,
		a.job_id AS application_job_id,
		a.match_id AS application_match_id,
		a.summary AS application_summary,
		a.cover_letter AS application_cover_letter,
		a.questions AS application_questions,
		a.materials_snapshot AS application_materials_snapshot,
		a.debug AS application_debug,
		a.created_at AS application_created_at,
		a.updated_at AS application_updated_at
`

func (r *ApplicationPacketRepository) UpdatePacket(ctx context.Context, packetID int, update models.ApplicationPacketUpdate) (*models.ApplicationPacket, error) {
	params, err := applicationParamsFromUpdate(packetID, update)
	if err != nil {
		return nil, err
	}

	query, args, err := sqlx.Named(updateApplicationPacketQuery, params)
	if err != nil {
		r.logger.ErrorContext(ctx, "bind application update failed", "application_id", packetID, "error", err)

		return nil, fmt.Errorf("bind application update: %w", err)
	}

	var row applicationRow
	if err := r.db.GetContext(ctx, &row, r.db.Rebind(query), args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrApplicationPacketNotFound
		}

		r.logger.ErrorContext(ctx, "update application packet failed", "application_id", packetID, "error", err)

		return nil, fmt.Errorf("update application packet: %w", err)
	}

	packet, err := row.ToDomain()
	if err != nil {
		r.logger.ErrorContext(ctx, "map updated application packet failed", "application_id", packetID, "error", err)

		return nil, err
	}

	return &packet, nil
}
