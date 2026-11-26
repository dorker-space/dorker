package models

import (
	"time"

	"github.com/google/uuid"
)

type EvidenceFolder struct {
	Path      string    `json:"path"`
	CreatedAt time.Time `json:"created_at"`
}

type Evidence struct {
	ID             uuid.UUID `json:"id"`
	FolderPath     string    `json:"folder_path"`
	Title          string    `json:"title"`
	Text           string    `json:"text"`
	UseForMatching bool      `json:"use_for_matching"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type MatchEvidence struct {
	MatchID       uuid.UUID   `json:"match_id"`
	InitializedAt *time.Time  `json:"initialized_at"`
	Evidence      []Evidence  `json:"evidence"`
	CheckedIDs    []uuid.UUID `json:"checked_ids"`
}
