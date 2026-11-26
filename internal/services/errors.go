package services

import "errors"

// Constructor dependency and configuration sentinel errors.
var (
	ErrNilLogger            = errors.New("logger cannot be nil")
	ErrNilRepository        = errors.New("repository cannot be nil")
	ErrNilMatchRepository   = errors.New("match repository cannot be nil")
	ErrNilClassifier        = errors.New("classifier cannot be nil")
	ErrNilProfileSnapshot   = errors.New("profile snapshot cannot be nil")
	ErrNilGenerator         = errors.New("generator cannot be nil")
	ErrNilDiscussionModel   = errors.New("discussion model cannot be nil")
	ErrNilTypeSafeClient    = errors.New("typesafe client cannot be nil")
	ErrInvalidUserID        = errors.New("user ID must be positive")
	ErrInvalidWorkerConfig  = errors.New("worker configuration values must be positive")
	ErrInvalidThreshold     = errors.New("reject block threshold must be between 0 and 1")
	ErrInvalidDiscussionCfg = errors.New("discussion configuration must specify positive owner and history limits")
)

// Domain and operational sentinel errors.
var (
	ErrJobNotFound                         = errors.New("job not found")
	ErrIncompleteJobMetadata               = errors.New("repository returned incomplete job metadata")
	ErrJobScraperNotConfigured             = errors.New("job scraping service is not configured")
	ErrJobScrapeFailed                     = errors.New("could not scrape or classify job")
	ErrJobMissingMatch                     = errors.New("job has no match")
	ErrMatchNotFound                       = errors.New("match not found")
	ErrUnpersistedMatch                    = errors.New("repository returned an unpersisted match")
	ErrInvalidReportMessage                = errors.New("report message must be between 1 and 16000 characters")
	ErrApplicationNotFound                 = errors.New("application not found")
	ErrUnpersistedApplication              = errors.New("repository returned an unpersisted application")
	ErrInvalidApplicationGenerationRequest = errors.New("invalid application generation request")
	ErrInvalidApplicationUpdate            = errors.New("invalid application update")
	ErrApplicationGenerationFailed         = errors.New("application generation failed")
	ErrProfileNotFound                     = errors.New("profile not found")
	ErrInvalidProfile                      = errors.New("invalid profile")
	ErrProfileEvidenceNotFound             = errors.New("one or more attached evidence files were not found")
	ErrDiscussionConflict                  = errors.New("discussion lifecycle conflict")
	ErrInvalidDiscussionMessage            = errors.New("discussion message must be between 1 and 16000 characters")
)

// LoginWallError indicates a scraped job page is blocked behind authentication or anti-bot checks.
type LoginWallError struct {
	Message string
}

// Error returns the client-safe login wall message.
func (e *LoginWallError) Error() string {
	if e == nil || e.Message == "" {
		return "job page is behind a login wall"
	}

	return e.Message
}

// DiscussionReplyError reports a reply failure after user-message persistence status is known.
type DiscussionReplyError struct {
	Saved bool
	Err   error
}

// Error returns the client-safe retry guidance without leaking provider internals.
func (e *DiscussionReplyError) Error() string {
	return "reply failed. reload the discussion before retrying"
}

// Unwrap returns the underlying failure cause for internal inspection.
func (e *DiscussionReplyError) Unwrap() error {
	if e == nil {
		return nil
	}

	return e.Err
}
