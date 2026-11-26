package models

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

type SuitabilityTier string

const (
	Suitable SuitabilityTier = "SUITABLE"
	Stretch  SuitabilityTier = "STRETCH"
	Runway   SuitabilityTier = "RUNWAY"
	Rejected SuitabilityTier = "REJECTED"
)

type PipelineStatus string

const (
	Pending       PipelineStatus = "PENDING"
	Applied       PipelineStatus = "APPLIED"
	Interviewing  PipelineStatus = "INTERVIEWING"
	Offer         PipelineStatus = "OFFER"
	Declined      PipelineStatus = "DECLINED"
	Ignored       PipelineStatus = "IGNORED"
	Skipped       PipelineStatus = "SKIPPED"
	RejectedEarly PipelineStatus = "REJECTED_EARLY"
	RejectedLate  PipelineStatus = "REJECTED_LATE"
	Ghosted       PipelineStatus = "GHOSTED"
)

type JobAnalytics struct {
	Summary string `json:"summary"`
	Pros    string `json:"pros"`
	Cons    string `json:"cons"`
}

// ProsParagraphs splits Pros on blank lines into trimmed non-empty paragraphs.
func (a JobAnalytics) ProsParagraphs() []string {
	return SplitParagraphs(a.Pros)
}

// ConsParagraphs splits Cons on blank lines into trimmed non-empty paragraphs.
func (a JobAnalytics) ConsParagraphs() []string {
	return SplitParagraphs(a.Cons)
}

// SplitParagraphs splits text on blank lines ("\n\n"), trims whitespace, and drops empty entries.
func SplitParagraphs(text string) []string {
	parts := strings.Split(text, "\n\n")
	paragraphs := make([]string, 0, len(parts))

	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			paragraphs = append(paragraphs, trimmed)
		}
	}

	return paragraphs
}

type MatchedJob struct {
	ID                       uuid.UUID       `json:"id"`
	JobID                    string          `json:"job_id"`
	TechnicalCapabilityScore float64         `json:"technical_capability_score"`
	StrategicValueScore      float64         `json:"strategic_value_score"`
	SuitabilityTier          SuitabilityTier `json:"suitability_tier"`
	PipelineStatus           PipelineStatus  `json:"pipeline_status"`
	CreatedAt                *time.Time      `json:"created_at,omitempty"`
	UpdatedAt                *time.Time      `json:"updated_at,omitempty"`
	JobSummary               *JobAnalytics   `json:"job_summary,omitempty"`
	RejectionReason          *string         `json:"rejection_reason,omitempty"`
	Debug                    *string         `json:"debug,omitempty"`
}

type MatchCounts struct {
	Suitable int `json:"suitable"`
	Runway   int `json:"runway"`
	Stretch  int `json:"stretch"`
	Rejected int `json:"rejected"`
}
