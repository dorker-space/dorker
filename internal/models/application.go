package models

import (
	"time"

	"github.com/google/uuid"
)

type Material struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type Question struct {
	Question string  `json:"question"`
	Answer   *string `json:"answer"`
}

type RequestedGeneration struct {
	CoverLetter bool `json:"cover_letter"`
	Questions   bool `json:"questions"`
}

// ApplicationGenerationRequest commands creating or regenerating selected draft sections.
type ApplicationGenerationRequest struct {
	GenerateCoverLetter bool     `json:"generate_cover_letter"`
	GenerateAnswers     bool     `json:"generate_answers"`
	Questions           []string `json:"questions"`
}

// GeneratedApplication holds structured generation outputs prior to persistence.
type GeneratedApplication struct {
	CoverLetter *string    `json:"cover_letter,omitempty"`
	Questions   []Question `json:"questions,omitempty"`
	Debug       *string    `json:"-"`
}

type OpenAIBaseResponse struct {
	Debug *string `json:"-"`
}

type RequestedCoverletter struct {
	OpenAIBaseResponse
	CoverLetter string `json:"cover_letter"`
}

type RequestedQuestions struct {
	OpenAIBaseResponse
	Questions []Question `json:"questions"`
}

type RequestedFullResponse struct {
	OpenAIBaseResponse
	CoverLetter string     `json:"cover_letter"`
	Questions   []Question `json:"questions"`
}

type RequestedFullGeneration = RequestedFullResponse

type ApplicationPacket struct {
	ID      int       `json:"id"`
	JobID   string    `json:"job_id"`
	MatchID uuid.UUID `json:"match_id"`

	Summary     *string    `json:"summary,omitempty"`
	CoverLetter *string    `json:"cover_letter"`
	Questions   []Question `json:"questions"`
	Materials   []Material `json:"materials"`
	Debug       *string    `json:"debug,omitempty"`

	CreatedAt *time.Time `json:"created_at,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}
