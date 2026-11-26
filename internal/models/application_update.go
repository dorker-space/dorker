package models

// ApplicationPacketUpdate preserves the distinction between omitted and null fields.
// A supplied Questions value must be non-nil; an empty slice clears the questions.
type ApplicationPacketUpdate struct {
	CoverLetter Optional[*string]
	Questions   Optional[[]Question]
	Debug       Optional[*string]
}
