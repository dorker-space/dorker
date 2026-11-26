//go:build integration

package repositories_test

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"dorker/internal/models"
	"dorker/internal/repositories"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func matchIntegrationRepo(t *testing.T) *repositories.MatchRepository {
	t.Helper()
	resetRepositoryTestDB(t)

	repo, err := repositories.NewMatchRepository(repositoryTestDB, matchUnitConfig(), repositoryLogger(t))
	require.NoError(t, err)

	return repo
}

func matchFixtureJob(t *testing.T, id string) {
	t.Helper()

	_, err := repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO companies (id, ats, slug, name)
		VALUES (-1, 'custom', 'synthetic', 'Synthetic Company') ON CONFLICT (id) DO NOTHING`)
	require.NoError(t, err)

	_, err = repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO jobs (id, ats_type, ats_id, url, title, company_id, location, description, is_normalized, fetched_at)
		VALUES ($1, 'custom', $1, 'https://example.org/job', 'Software Engineer', -1,
			'Remote, Europe', 'Build Python backend microservices.', TRUE, CURRENT_TIMESTAMP - interval '1 hour')`, id)
	require.NoError(t, err)
}

func matchFixtureMatch(t *testing.T, jobID string, iteration int, tier models.SuitabilityTier, status models.PipelineStatus, version string, created time.Time) uuid.UUID {
	t.Helper()

	id := uuid.New()
	_, err := repositoryTestDB.ExecContext(t.Context(), `
		INSERT INTO matches (id, job_id, iteration, suitability_tier, pipeline_status, version, model, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'other-model', $7, $7)`, id, jobID, iteration, tier, status, version, created)
	require.NoError(t, err)

	return id
}

func matchFixtureExec(t *testing.T, query string, args ...any) {
	t.Helper()

	_, err := repositoryTestDB.ExecContext(t.Context(), query, args...)
	require.NoError(t, err)
}

func matchJobIDs(jobs []models.Job) []string {
	ids := make([]string, len(jobs))
	for i, job := range jobs {
		ids[i] = job.ID
	}

	return ids
}

func TestMatchPersistenceIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	matchFixtureJob(t, "persisted")

	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	debug := `{"provider":"synthetic","raw":[1,true]}`
	reason := "Synthetic reason"
	input := models.MatchedJob{
		ID: uuid.New(), JobID: "persisted", SuitabilityTier: models.Stretch,
		TechnicalCapabilityScore: 0.81234567890123, StrategicValueScore: 0.92345678901234,
		PipelineStatus: models.Applied, CreatedAt: &old, UpdatedAt: &old,
		JobSummary: &models.JobAnalytics{Summary: "Scope", Pros: "Growth", Cons: "Risk"},
		Debug:      &debug, RejectionReason: &reason,
	}
	before := time.Now().Add(-time.Second)
	saved, err := repo.SaveMatch(t.Context(), input)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, input.ID, saved.ID)
	assert.Equal(t, input.JobSummary, saved.JobSummary)
	assert.Equal(t, input.TechnicalCapabilityScore, saved.TechnicalCapabilityScore)
	assert.Equal(t, input.StrategicValueScore, saved.StrategicValueScore)
	assert.Equal(t, input.RejectionReason, saved.RejectionReason)
	assert.Equal(t, models.Pending, saved.PipelineStatus)
	require.NotNil(t, saved.CreatedAt)
	require.NotNil(t, saved.UpdatedAt)
	assert.True(t, saved.CreatedAt.After(before))
	assert.True(t, saved.CreatedAt.Equal(*saved.UpdatedAt))
	require.NotNil(t, saved.Debug)
	assert.JSONEq(t, debug, *saved.Debug)

	var metadata struct {
		Model      string  `db:"model"`
		Version    string  `db:"version"`
		Iteration  int     `db:"iteration"`
		Confidence float64 `db:"confidence_score"`
		Analytics  []byte  `db:"analytics"`
	}
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &metadata,
		`SELECT model, version, iteration, confidence_score, analytics FROM matches WHERE id=$1`, input.ID))
	assert.Equal(t, "synthetic", metadata.Model)
	assert.Equal(t, "0.3.1", metadata.Version)
	assert.Equal(t, 2, metadata.Iteration)
	assert.Zero(t, metadata.Confidence)
	assert.Nil(t, metadata.Analytics)

	job, err := repo.GetJobByMatchID(t.Context(), input.ID)
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, saved, job.Match)
	assert.Equal(t, &models.Company{ID: -1, Name: "Synthetic Company"}, job.Company)
	assert.Equal(t, []string{}, job.Questions)
	require.NotNil(t, job.FetchedAt)

	_, err = repo.SaveMatch(t.Context(), input)

	var pgErr *pq.Error
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "23505", pgErr.SQLState())

	input.ID, input.JobID = uuid.New(), "missing"
	_, err = repo.SaveMatch(t.Context(), input)
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "23503", pgErr.SQLState())

	input.JobID = "persisted"
	invalidDebug := "not JSON"
	input.Debug = &invalidDebug
	_, err = repo.SaveMatch(t.Context(), input)
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "22P02", pgErr.SQLState())

	// Explicit identities, including the zero UUID, are not silently replaced.
	input = models.MatchedJob{ID: uuid.Nil, JobID: "persisted", SuitabilityTier: models.Rejected}
	saved, err = repo.SaveMatch(t.Context(), input)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, saved.ID)
	assert.Nil(t, saved.JobSummary)
	assert.Nil(t, saved.Debug)
	assert.Zero(t, saved.TechnicalCapabilityScore)
}

func TestMatchMutationAndDeletionSemanticsIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	matchFixtureJob(t, "mutations")

	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	id := matchFixtureMatch(t, "mutations", 1, models.Suitable, models.Pending, "0.1.0", old)
	matchFixtureExec(t, `UPDATE matches SET job_summary=' Historical prose ', debug='{"raw":true}'::jsonb WHERE id=$1`, id)

	job, err := repo.GetJobByMatchID(t.Context(), id)
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, &models.JobAnalytics{Summary: " Historical prose "}, job.Match.JobSummary)
	assert.True(t, job.Match.CreatedAt.Equal(old))
	latest, err := repo.GetLatestMatchByJobID(t.Context(), "mutations")
	require.NoError(t, err)
	assert.Equal(t, job.Match.ID, latest.Match.ID)

	summary := models.JobAnalytics{Summary: "Updated", Pros: "Growth", Cons: "Risk"}
	require.NoError(t, repo.UpdateSummary(t.Context(), id, summary))
	job, err = repo.GetJobByMatchID(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, &summary, job.Match.JobSummary)
	assert.True(t, job.Match.UpdatedAt.Equal(old), "summary writes do not change updated_at")

	require.NoError(t, repo.AppendQuestion(t.Context(), id, " Question, \"quoted\" "))
	require.NoError(t, repo.AppendQuestion(t.Context(), id, " Question, \"quoted\" "))
	job, err = repo.GetJobByMatchID(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, []string{" Question, \"quoted\" ", " Question, \"quoted\" "}, job.Questions)

	require.ErrorIs(t, repo.ReportMatch(t.Context(), id, " \n "), repositories.ErrEmptyReportMessage)
	require.NoError(t, repo.ReportMatch(t.Context(), id, "  Wrong assessment  "))
	require.NoError(t, repo.UpdatePipelineStatus(t.Context(), id, models.Applied))
	job, err = repo.GetJobByMatchID(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, models.Applied, job.Match.PipelineStatus)
	assert.Equal(t, models.Suitable, job.Match.SuitabilityTier)
	assert.True(t, job.Match.UpdatedAt.After(old))

	var report struct {
		Reported bool   `db:"reported"`
		Message  string `db:"report_message"`
	}
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &report,
		`SELECT reported, report_message FROM matches WHERE id=$1`, id))
	assert.True(t, report.Reported)
	assert.Equal(t, "Wrong assessment", report.Message)

	debug, err := repo.GetMatchDebug(t.Context(), id)
	require.NoError(t, err)
	require.NotNil(t, debug)
	assert.JSONEq(t, `{"raw":true}`, *debug)
	matchFixtureExec(t, `UPDATE matches SET debug=NULL WHERE id=$1`, id)
	debug, err = repo.GetMatchDebug(t.Context(), id)
	require.NoError(t, err)
	assert.Nil(t, debug)

	matchFixtureExec(t, `UPDATE jobs SET deleted_at=CURRENT_TIMESTAMP WHERE id='mutations'`)
	job, err = repo.GetJobByMatchID(t.Context(), id)
	require.NoError(t, err)
	assert.Nil(t, job)
	job, err = repo.GetLatestMatchByJobID(t.Context(), "mutations")
	require.NoError(t, err)
	assert.Nil(t, job)
	_, err = repo.GetMatchDebug(t.Context(), id)
	require.ErrorIs(t, err, repositories.ErrMatchNotFound)
	require.ErrorIs(t, repo.ReportMatch(t.Context(), id, "Report"), repositories.ErrMatchNotFound)
	require.ErrorIs(t, repo.UpdatePipelineStatus(t.Context(), id, models.Pending), repositories.ErrMatchNotFound)

	// These two updates and inserts intentionally retain Python's less strict behavior.
	require.NoError(t, repo.UpdateSummary(t.Context(), id, models.JobAnalytics{Summary: "Deleted job summary"}))
	require.NoError(t, repo.AppendQuestion(t.Context(), id, "Deleted job question"))

	var storedSummary string
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &storedSummary, `SELECT job_summary FROM matches WHERE id=$1`, id))
	assert.JSONEq(t, `{"summary":"Deleted job summary","pros":"","cons":""}`, storedSummary)

	var questions pq.StringArray
	require.NoError(t, repositoryTestDB.GetContext(t.Context(), &questions, `SELECT questions FROM jobs WHERE id='mutations'`))
	assert.Equal(t, "Deleted job question", questions[len(questions)-1])
	_, err = repo.SaveMatch(t.Context(), models.MatchedJob{ID: uuid.New(), JobID: "mutations", SuitabilityTier: models.Suitable})
	require.NoError(t, err)

	missing := uuid.New()
	require.NoError(t, repo.UpdateSummary(t.Context(), missing, summary))
	require.NoError(t, repo.AppendQuestion(t.Context(), missing, "Question"))
	require.ErrorIs(t, repo.ReportMatch(t.Context(), missing, "Report"), repositories.ErrMatchNotFound)
	require.ErrorIs(t, repo.UpdatePipelineStatus(t.Context(), missing, models.Pending), repositories.ErrMatchNotFound)
	_, err = repo.GetMatchDebug(t.Context(), missing)
	require.ErrorIs(t, err, repositories.ErrMatchNotFound)
}

func TestMatchLatestSelectionAndFiltersIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

	for _, id := range []string{"history", "date", "uuid", "semantic", "deleted", "old"} {
		matchFixtureJob(t, id)
	}

	matchFixtureMatch(t, "history", 1, models.Suitable, models.Pending, "0.3.0", base.Add(10*time.Hour))
	historyLatest := matchFixtureMatch(t, "history", 2, models.Rejected, models.Applied, "v0.3.0", base)
	historyIneligible := matchFixtureMatch(t, "history", 3, models.Suitable, models.Pending, "0.2.9", base.Add(20*time.Hour))
	matchFixtureMatch(t, "date", 2, models.Suitable, models.Pending, "0.3.0", base.Add(time.Hour))
	dateLatest := matchFixtureMatch(t, "date", 2, models.Stretch, models.Pending, "0.3.0", base.Add(2*time.Hour))
	uuidA := matchFixtureMatch(t, "uuid", 1, models.Runway, models.Pending, "0.3.0", base.Add(3*time.Hour))
	uuidB := matchFixtureMatch(t, "uuid", 1, models.Runway, models.Pending, "0.3.0", base.Add(3*time.Hour))

	uuidLatest := uuidA
	if uuidB.String() > uuidA.String() {
		uuidLatest = uuidB
	}

	semanticLatest := matchFixtureMatch(t, "semantic", 1, models.Suitable, models.Pending, "0.10.0", base.Add(4*time.Hour))
	matchFixtureMatch(t, "deleted", 1, models.Suitable, models.Pending, "0.3.0", base)
	matchFixtureMatch(t, "old", 1, models.Suitable, models.Pending, "0.2.9", base)
	matchFixtureExec(t, `UPDATE jobs SET deleted_at=CURRENT_TIMESTAMP WHERE id='deleted'`)

	jobs, total, err := repo.GetMatches(t.Context(), nil, nil, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, 4, total)
	assert.Equal(t, []string{"semantic", "uuid", "date", "history"}, matchJobIDs(jobs))
	require.Len(t, jobs, 4)
	assert.Equal(t, []uuid.UUID{semanticLatest, uuidLatest, dateLatest, historyLatest}, []uuid.UUID{
		jobs[0].Match.ID, jobs[1].Match.ID, jobs[2].Match.ID, jobs[3].Match.ID,
	})

	for _, job := range jobs {
		assert.NotNil(t, job.Company)
		assert.NotNil(t, job.Match.CreatedAt)
		assert.NotNil(t, job.Match.UpdatedAt)
	}

	jobs, total, err = repo.GetMatches(t.Context(), []models.SuitabilityTier{models.Suitable}, []string{"PENDING"}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Equal(t, []string{"semantic"}, matchJobIDs(jobs), "older suitable history must not replace latest rejected history")

	jobs, total, err = repo.GetMatches(t.Context(), nil, nil, 1, 1)
	require.NoError(t, err)
	assert.Equal(t, 4, total)
	assert.Equal(t, []string{"uuid"}, matchJobIDs(jobs))
	jobs, total, err = repo.GetMatches(t.Context(), nil, nil, 1, 99)
	require.NoError(t, err)
	assert.Equal(t, 4, total)
	assert.Equal(t, []models.Job{}, jobs)

	for _, emptyTiers := range []bool{false, true} {
		var (
			tiers    []models.SuitabilityTier
			statuses []string
		)

		if emptyTiers {
			tiers = []models.SuitabilityTier{}
		} else {
			statuses = []string{}
		}

		jobs, total, err = repo.GetMatches(t.Context(), tiers, statuses, 50, 0)
		require.NoError(t, err)
		assert.Empty(t, jobs)
		assert.Zero(t, total)
	}

	counts, err := repo.GetMatchesStats(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, models.MatchCounts{Suitable: 1, Runway: 1, Stretch: 1, Rejected: 1}, counts)
	counts, err = repo.GetMatchesStats(t.Context(), []string{"PENDING"})
	require.NoError(t, err)
	assert.Equal(t, models.MatchCounts{Suitable: 1, Runway: 1, Stretch: 1}, counts)
	counts, err = repo.GetMatchesStats(t.Context(), []string{})
	require.NoError(t, err)
	assert.Equal(t, models.MatchCounts{}, counts)

	// Detail reads deliberately see versions excluded from listing compatibility.
	detail, err := repo.GetLatestMatchByJobID(t.Context(), "history")
	require.NoError(t, err)
	require.NotNil(t, detail)
	assert.Equal(t, historyIneligible, detail.Match.ID)
}

func TestMatchApplicationEligibilityIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

	statuses := []models.PipelineStatus{models.Applied, models.Interviewing, models.Offer, models.Ghosted,
		models.RejectedEarly, models.RejectedLate, models.Declined, models.Ignored, models.Skipped}
	for i, status := range statuses {
		id := string(status)
		matchFixtureJob(t, id)
		matchFixtureMatch(t, id, 1, models.Suitable, status, "0.3.0", base.Add(time.Duration(i)*time.Hour))
	}

	for _, jobID := range []string{"pending-live", "pending-none", "pending-deleted", "history", "old-packet", "deleted-job"} {
		matchFixtureJob(t, jobID)

		id := matchFixtureMatch(t, jobID, 1, models.Suitable, models.Pending, "0.3.0", base.Add(20*time.Hour))
		if jobID != "pending-none" {
			matchFixtureExec(t, `INSERT INTO applications (job_id, match_id) VALUES ($1, $2)`, jobID, id)
		}

		switch jobID {
		case "pending-live":
			matchFixtureExec(t, `UPDATE matches SET updated_at=$2 WHERE id=$1`, id, base.Add(-time.Hour))
		case "pending-deleted":
			matchFixtureExec(t, `UPDATE applications SET deleted_at=CURRENT_TIMESTAMP WHERE match_id=$1`, id)
		case "history":
			matchFixtureMatch(t, jobID, 2, models.Suitable, models.Ignored, "0.3.0", base.Add(21*time.Hour))
		case "old-packet":
			matchFixtureMatch(t, jobID, 2, models.Suitable, models.Pending, "0.3.0", base.Add(21*time.Hour))
		case "deleted-job":
			matchFixtureExec(t, `UPDATE jobs SET deleted_at=CURRENT_TIMESTAMP WHERE id=$1`, jobID)
		}
	}

	jobs, total, err := repo.GetApplicationMatches(t.Context(), nil, nil, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, 8, total)
	assert.Equal(t, []string{"DECLINED", "REJECTED_LATE", "REJECTED_EARLY", "GHOSTED", "OFFER", "INTERVIEWING", "APPLIED", "pending-live"}, matchJobIDs(jobs))

	for _, job := range jobs {
		assert.Nil(t, job.Application)
	}

	jobs, total, err = repo.GetApplicationMatches(t.Context(), nil, []string{"PENDING"}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Equal(t, []string{"pending-live"}, matchJobIDs(jobs))
	jobs, total, err = repo.GetApplicationMatches(t.Context(), []models.SuitabilityTier{models.Rejected}, nil, 50, 0)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, jobs)
	jobs, total, err = repo.GetApplicationMatches(t.Context(), []models.SuitabilityTier{}, nil, 50, 0)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, jobs)
	jobs, total, err = repo.GetApplicationMatches(t.Context(), nil, []string{}, 50, 0)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, jobs)
	jobs, total, err = repo.GetApplicationMatches(t.Context(), nil, nil, 1, 99)
	require.NoError(t, err)
	assert.Equal(t, 8, total)
	assert.Equal(t, []models.Job{}, jobs)
}

func TestMatchPendingSummariesIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	base := time.Now().UTC()

	matchFixtureJob(t, "pending")
	matchFixtureJob(t, "deleted")
	first := matchFixtureMatch(t, "pending", 1, models.Suitable, models.Pending, "0.3.0", base)
	second := matchFixtureMatch(t, "pending", 2, models.Stretch, models.Applied, "0.10.0", base)
	matchFixtureExec(t, `UPDATE matches SET job_summary='  ' WHERE id=$1`, second)
	matchFixtureMatch(t, "pending", 3, models.Rejected, models.Pending, "0.3.0", base)
	matchFixtureMatch(t, "pending", 4, models.Suitable, models.Pending, "0.2.9", base)
	complete := matchFixtureMatch(t, "pending", 5, models.Suitable, models.Pending, "0.3.0", base)
	matchFixtureExec(t, `UPDATE matches SET job_summary='{"summary":""}' WHERE id=$1`, complete)
	matchFixtureMatch(t, "deleted", 1, models.Suitable, models.Pending, "0.3.0", base)
	matchFixtureExec(t, `UPDATE jobs SET deleted_at=CURRENT_TIMESTAMP WHERE id='deleted'`)

	expected := []uuid.UUID{first, second}
	sort.Slice(expected, func(i, j int) bool { return expected[i].String() < expected[j].String() })

	ids, err := repo.GetPendingSummaryMatchIDs(t.Context(), 100)
	require.NoError(t, err)
	assert.Equal(t, expected, ids, "all eligible matches are considered, not only latest")
	ids, err = repo.GetPendingSummaryMatchIDs(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, expected[:1], ids)
	ids, err = repo.GetPendingSummaryMatchIDs(t.Context(), 0)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{}, ids)
}

func TestMatchLegacyNavigationIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	base := time.Now().UTC().Truncate(time.Second)

	matchFixtureExec(t, `INSERT INTO companies (id, ats, slug, name, tier) VALUES
		(1, 'custom', 'one', 'One', 1), (2, 'custom', 'two', 'Two', 2)`)

	for i, jobID := range []string{"suitable-new", "suitable-old", "suitable-tier-two", "runway", "stretch", "rejected", "applied", "old-version", "deleted"} {
		matchFixtureJob(t, jobID)

		companyID := 1
		if jobID == "suitable-tier-two" {
			companyID = 2
		}

		matchFixtureExec(t, `UPDATE jobs SET company_id=$2, posted_at=$3 WHERE id=$1`, jobID, companyID, base.Add(-time.Duration(i)*time.Hour))

		tier, status, version := models.Suitable, models.Pending, "0.3.0"

		switch jobID {
		case "runway":
			tier = models.Runway
		case "stretch":
			tier = models.Stretch
		case "rejected":
			tier = models.Rejected
		case "applied":
			status = models.Applied
		case "old-version":
			version = "0.2.9"
		case "deleted":
			matchFixtureExec(t, `UPDATE jobs SET deleted_at=CURRENT_TIMESTAMP WHERE id=$1`, jobID)
		}

		matchFixtureMatch(t, jobID, 1, tier, status, version, base)
	}

	// A newer applied match must not remove the historical pending navigation entry.
	matchFixtureMatch(t, "suitable-new", 2, models.Suitable, models.Applied, "0.3.0", base)
	matchFixtureExec(t, `UPDATE jobs SET posted_at=$1 WHERE id='suitable-tier-two'`, base.Add(time.Hour))

	tiers := []models.SuitabilityTier{models.Stretch, models.Runway, models.Suitable}
	for offset, expected := range []string{"suitable-new", "suitable-old", "suitable-tier-two", "runway", "stretch"} {
		job, err := repo.GetMatchedJob(t.Context(), tiers, offset)
		require.NoError(t, err)
		require.NotNil(t, job)
		assert.Equal(t, expected, job.ID)
		assert.Equal(t, models.Pending, job.Match.PipelineStatus)
	}

	job, err := repo.GetMatchedJob(t.Context(), tiers, 99)
	require.NoError(t, err)
	assert.Nil(t, job)
	job, err = repo.GetMatchedJob(t.Context(), []models.SuitabilityTier{}, 0)
	require.NoError(t, err)
	assert.Nil(t, job)
}

func TestMatchCandidateRoleStackAndLocationFiltersIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	roles := []struct {
		title       string
		description string
		want        bool
	}{
		{title: "Software Engineer", description: "Build Python services.", want: true},
		{title: "Senior Software Engineer", description: "Build Python services with frontend and QA colleagues.", want: true},
		{title: "AI Engineer", description: "Use C# for inference.", want: true},
		{title: "ML Engineer", description: "Build .NET services.", want: true},
		{title: "Machine_Learning Developer", description: "Build C++ services.", want: true},
		{title: "Platform Engineering Intern", description: "Build Golang services.", want: true},
		{title: "Infrastructure Development Internship", description: "Build dotnet services.", want: true},
		{title: "Cloud Engineer", description: "Build Python services.", want: true},
		{title: "DevOps Engineer", description: "Build Python automation.", want: true},
		{title: "Site Reliability Engineer", description: "Build golang automation.", want: true},
		{title: "Python Developer", description: "Build services.", want: true},
		{title: "Golang Engineer", description: "Build services.", want: true},
		{title: "Go Engineer", description: "Build services.", want: true},
		{title: "Backend Developer", description: "Build Python services.", want: true},
		{title: "SRE", description: "Build Python automation.", want: true},
		{title: "Engineer", description: "Build Python backend services.", want: true},
		{title: "Developer", description: "Build Python distributed systems.", want: true},
		{title: "Software Engineer", description: "Build services with Go concurrency.", want: true},
		{title: "Software Engineer", description: "Experience with Go is required.", want: true},
		{title: "Software Engineer", description: "Build ASP.NET services.", want: true},
		{title: "Software Engineer", description: "Build Java services."},
		{title: "Data Engineer", description: "Use Python for data analysis."},
		{title: "Recruiter", description: "Hire Python backend engineers."},
		{title: "Software Engineer", description: "Build backend systems and go to market."},
		{title: "Software Engineer", description: "Build backend systems for Google."},
		{title: "Marketing Manager", description: "Build Python backend services."},
	}
	expected := []string{}

	for i, role := range roles {
		id := fmt.Sprintf("role-%02d", i)
		matchFixtureJob(t, id)
		matchFixtureExec(t, `UPDATE jobs SET title=$2, description=$3 WHERE id=$1`, id, role.title, role.description)

		if role.want {
			expected = append(expected, id)
		}
	}

	for i, title := range []string{
		"Lead Software Engineer", "Principal Software Engineer", "Staff Software Engineer", "Director Software Engineer",
		"Architect Software Engineer", "Manager Software Engineer", "VP Software Engineer", "Head Software Engineer", "Executive Software Engineer",
		"Frontend Engineer", "Front-end Engineer", "UI Engineer", "iOS Engineer", "Android Engineer", "Flutter Engineer",
		"React Native Engineer", "PHP Engineer", "WordPress Engineer", "Magento Engineer", "Ruby on Rails Engineer",
		"Network Engineer", "Angular Engineer", "QA Engineer", "SDET Engineer", "Support Engineer", "Sales Engineer",
		"Solutions Engineer", "Solution Engineer", "Test Engineer", "Testing Engineer", "Quality Engineer", "Lead_Software_Engineer",
	} {
		id := fmt.Sprintf("blocked-%02d", i)
		matchFixtureJob(t, id)
		matchFixtureExec(t, `UPDATE jobs SET title=$2 WHERE id=$1`, id, title)
	}

	for i, location := range []string{"Ukraine", "Europe", "Remote", "EMEA", "Worldwide", "Global", "віддалено", "Київ", "Kyiv", "Kyev"} {
		id := fmt.Sprintf("location-%02d", i)
		matchFixtureJob(t, id)
		matchFixtureExec(t, `UPDATE jobs SET location=$2 WHERE id=$1`, id, location)
		expected = append(expected, id)
	}

	matchFixtureJob(t, "wrong-location")
	matchFixtureExec(t, `UPDATE jobs SET location='New York, USA' WHERE id='wrong-location'`)
	matchFixtureJob(t, "null-location")
	matchFixtureExec(t, `UPDATE jobs SET location=NULL WHERE id='null-location'`)

	jobs, err := repo.GetMatchedJobs(t.Context(), 7*24*time.Hour, 1000)
	require.NoError(t, err)
	assert.ElementsMatch(t, expected, matchJobIDs(jobs))

	for _, job := range jobs {
		assert.Equal(t, &models.Company{ID: -1, Name: "Synthetic Company"}, job.Company)
		assert.Nil(t, job.Match)
	}
}

func TestMatchCandidateStateVersionsAndFallbackIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	base := time.Now().UTC().Truncate(time.Second)

	for _, id := range []string{
		"eligible", "old-match", "equal-version", "newer-version", "prefixed-version", "unnormalized",
		"deleted", "blank", "old-fetched", "old-posted", "new-posted",
	} {
		matchFixtureJob(t, id)
	}

	matchFixtureMatch(t, "old-match", 1, models.Suitable, models.Pending, "v0.2.9", base)
	matchFixtureMatch(t, "equal-version", 1, models.Rejected, models.Skipped, "0.3.0", base)
	matchFixtureMatch(t, "newer-version", 1, models.Suitable, models.Pending, "0.10.0", base)
	matchFixtureMatch(t, "prefixed-version", 1, models.Suitable, models.Pending, "v0.3.1", base)
	matchFixtureExec(t, `UPDATE jobs SET is_normalized=FALSE WHERE id='unnormalized'`)
	matchFixtureExec(t, `UPDATE jobs SET deleted_at=CURRENT_TIMESTAMP WHERE id='deleted'`)
	matchFixtureExec(t, `UPDATE jobs SET description='   ' WHERE id='blank'`)
	matchFixtureExec(t, `UPDATE jobs SET fetched_at=$1 WHERE id IN ('old-fetched', 'new-posted')`, base.Add(-10*24*time.Hour))
	matchFixtureExec(t, `UPDATE jobs SET posted_at=$1 WHERE id='old-posted'`, base.Add(-10*24*time.Hour))
	matchFixtureExec(t, `UPDATE jobs SET posted_at=$1 WHERE id='new-posted'`, base)

	jobs, err := repo.GetMatchedJobs(t.Context(), 7*24*time.Hour, 1000)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eligible", "old-match", "new-posted"}, matchJobIDs(jobs))

	// Empty minimum version falls back to the configured current version (0.10 > 0.3).
	cfg := matchUnitConfig()
	cfg.Matches.CurrentVersion, cfg.Matches.MinAcceptedVersion = "0.10.0", ""
	fallback, err := repositories.NewMatchRepository(repositoryTestDB, cfg, repositoryLogger(t))
	require.NoError(t, err)
	jobs, err = fallback.GetMatchedJobs(t.Context(), 7*24*time.Hour, 1000)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eligible", "old-match", "equal-version", "prefixed-version", "new-posted"}, matchJobIDs(jobs))

	counts, err := fallback.GetMatchesStats(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, models.MatchCounts{Suitable: 1}, counts)
	ids, err := fallback.GetPendingSummaryMatchIDs(t.Context(), 100)
	require.NoError(t, err)
	assert.Len(t, ids, 1)
}

func TestMatchCandidateRankingDatesLimitsAndIntervalsIntegration(t *testing.T) {
	repo := matchIntegrationRepo(t)
	base := time.Now().UTC().Truncate(time.Second)

	for _, id := range []string{"a", "b", "newest", "highest-rank"} {
		matchFixtureJob(t, id)
		matchFixtureExec(t, `UPDATE jobs SET fetched_at=$2 WHERE id=$1`, id, base.Add(-2*time.Hour))
	}

	matchFixtureExec(t, `UPDATE jobs SET fetched_at=$1 WHERE id='newest'`, base.Add(-time.Hour))
	matchFixtureExec(t, `UPDATE jobs SET title='Golang Python Software Engineer', fetched_at=$1 WHERE id='highest-rank'`, base.Add(-3*time.Hour))
	jobs, err := repo.GetMatchedJobs(t.Context(), 7*24*time.Hour, 100)
	require.NoError(t, err)
	assert.Equal(t, []string{"highest-rank", "newest", "a", "b"}, matchJobIDs(jobs))
	jobs, err = repo.GetMatchedJobs(t.Context(), 7*24*time.Hour, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"highest-rank", "newest"}, matchJobIDs(jobs))
	jobs, err = repo.GetMatchedJobs(t.Context(), 90*time.Minute, 100)
	require.NoError(t, err)
	assert.Equal(t, []string{"newest"}, matchJobIDs(jobs))
	jobs, err = repo.GetMatchedJobs(t.Context(), 7*24*time.Hour, 0)
	require.NoError(t, err)
	assert.Equal(t, []models.Job{}, jobs)

	// PostgreSQL semantic-version failures retain the underlying driver error.
	cfg := &repositories.Config{Matches: repositories.MatchesConfig{CurrentVersion: "not-semver"}}
	invalid, err := repositories.NewMatchRepository(repositoryTestDB, cfg, repositoryLogger(t))
	require.NoError(t, err)
	_, err = invalid.GetMatchedJobs(t.Context(), time.Hour, 10)

	var pgErr *pq.Error
	require.ErrorAs(t, err, &pgErr)
}
