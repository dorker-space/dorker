package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dorker/internal/logger"
	"dorker/internal/models"
	"dorker/internal/services"

	"github.com/gorilla/mux"
)

const maxScrapeURLLength = 2083

// JobService defines domain operations consumed by JobHandler.
type JobService interface {
	ListJobs(ctx context.Context, limit, offset int) ([]models.Job, int, error)
	GetJobByID(ctx context.Context, jobID string) (*models.Job, error)
	ScrapeJob(ctx context.Context, rawURL string) (*models.Job, *models.MatchedJob, error)
}

// JobResponse serializes a job posting using the HTTP contract shape.
type JobResponse struct {
	ID             string     `json:"id"`
	Title          string     `json:"title"`
	Company        *string    `json:"company"`
	Location       *string    `json:"location"`
	Description    string     `json:"description"`
	URL            string     `json:"url"`
	ApplyURL       *string    `json:"apply_url"`
	ATSType        string     `json:"ats_type"`
	EmploymentType *string    `json:"employment_type"`
	Questions      []string   `json:"questions"`
	SalaryMin      *float64   `json:"salary_min"`
	SalaryMax      *float64   `json:"salary_max"`
	SalaryCurrency *string    `json:"salary_currency"`
	PostedAt       *time.Time `json:"posted_at"`
	FetchedAt      *time.Time `json:"fetched_at"`
}

// JobsResponse serializes a paginated job list.
type JobsResponse struct {
	Jobs   []JobResponse `json:"jobs"`
	Total  int           `json:"total"`
	Limit  int           `json:"limit"`
	Offset int           `json:"offset"`
}

// ScrapeJobRequest represents the JSON body for live job scraping.
type ScrapeJobRequest struct {
	URL string `json:"url"`
}

// ScrapeJobResponse serializes the persisted job and newly scored match.
type ScrapeJobResponse struct {
	Job   JobResponse   `json:"job"`
	Match MatchResponse `json:"match"`
}

// JobResponseFromDomain converts a domain Job model into an HTTP JobResponse DTO.
func JobResponseFromDomain(job models.Job) JobResponse {
	var company *string

	if job.Company != nil {
		name := job.Company.Name
		company = &name
	}

	jobURL := ""
	if job.URL != nil {
		jobURL = *job.URL
	}

	atsType := ""
	if job.ATS != nil {
		atsType = *job.ATS
	}

	questions := make([]string, len(job.Questions))
	copy(questions, job.Questions)

	return JobResponse{
		ID:             job.ID,
		Title:          job.Title,
		Company:        company,
		Location:       job.Location,
		Description:    job.Description,
		URL:            jobURL,
		ApplyURL:       job.ApplyURL,
		ATSType:        atsType,
		EmploymentType: job.EmploymentType,
		Questions:      questions,
		SalaryMin:      job.SalaryMin,
		SalaryMax:      job.SalaryMax,
		SalaryCurrency: job.SalaryCurrency,
		PostedAt:       job.PostedAt,
		FetchedAt:      job.FetchedAt,
	}
}

// JobHandler exposes HTTP endpoints for job queries and live scraping.
type JobHandler struct {
	service JobService
	logger  logger.Logger
}

// NewJobHandler constructs a JobHandler with validated dependencies.
func NewJobHandler(service JobService, logger logger.Logger) (*JobHandler, error) {
	if service == nil {
		return nil, ErrNilService
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	return &JobHandler{
		service: service,
		logger:  logger,
	}, nil
}

// RegisterRoutes mounts job endpoints onto router.
func (h *JobHandler) RegisterRoutes(router *mux.Router) {
	router.HandleFunc("/api/jobs", h.ListJobs).Methods(http.MethodGet)
	router.HandleFunc("/api/jobs/scrape", h.ScrapeJob).Methods(http.MethodPost)
	router.HandleFunc("/api/jobs/{id}", h.GetJobByID).Methods(http.MethodGet)
}

// ListJobs returns paginated jobs ordered according to repository semantics.
func (h *JobHandler) ListJobs(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := parsePagination(r.URL.Query())
	if err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidPagination)

		return
	}

	jobs, total, err := h.service.ListJobs(r.Context(), limit, offset)
	if err != nil {
		writeInternalError(w, h.logger, "failed to list jobs", err, "limit", limit, "offset", offset)

		return
	}

	items := make([]JobResponse, len(jobs))
	for i, job := range jobs {
		items[i] = JobResponseFromDomain(job)
	}

	WriteJSONResponse(w, http.StatusOK, JobsResponse{
		Jobs:   items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	})
}

// GetJobByID returns a single job posting by its opaque ID.
func (h *JobHandler) GetJobByID(w http.ResponseWriter, r *http.Request) {
	jobID := mux.Vars(r)["id"]
	if strings.TrimSpace(jobID) == "" {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, "Invalid job id.")

		return
	}

	job, err := h.service.GetJobByID(r.Context(), jobID)
	if err != nil {
		if errors.Is(err, services.ErrJobNotFound) {
			WriteErrorResponse(w, http.StatusNotFound, detailJobNotFound)

			return
		}

		writeInternalError(w, h.logger, "failed to get job", err, "job_id", jobID)

		return
	}

	WriteJSONResponse(w, http.StatusOK, JobResponseFromDomain(*job))
}

// ScrapeJob scrapes and classifies a single job posting URL.
func (h *JobHandler) ScrapeJob(w http.ResponseWriter, r *http.Request) {
	var req ScrapeJobRequest
	if err := DecodeStrictJSON(r.Body, &req); err != nil {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, detailInvalidBody)

		return
	}

	validURL, ok := validateScrapeURL(req.URL)
	if !ok {
		WriteErrorResponse(w, http.StatusUnprocessableEntity, "Invalid job URL.")

		return
	}

	job, match, err := h.service.ScrapeJob(r.Context(), validURL)
	if err != nil {
		h.writeScrapeError(w, err, validURL)

		return
	}

	WriteJSONResponse(w, http.StatusCreated, ScrapeJobResponse{
		Job:   JobResponseFromDomain(*job),
		Match: MatchResponseFromDomain(*match),
	})
}

func (h *JobHandler) writeScrapeError(w http.ResponseWriter, err error, rawURL string) {
	if errors.Is(err, services.ErrJobScraperNotConfigured) {
		WriteErrorResponse(w, http.StatusServiceUnavailable, "Job scraping service is not configured.")

		return
	}

	var loginErr *services.LoginWallError
	if errors.As(err, &loginErr) {
		WriteErrorResponse(w, http.StatusBadGateway, loginErr.Error())

		return
	}

	if errors.Is(err, services.ErrJobScrapeFailed) {
		WriteErrorResponse(w, http.StatusBadGateway, err.Error())

		return
	}

	writeInternalError(w, h.logger, "failed to scrape job", err, "url", rawURL)
}

func validateScrapeURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxScrapeURLLength || strings.ContainsAny(trimmed, " \t\n\r") {
		return "", false
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}

	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return "", false
	}

	return parsed.String(), true
}
