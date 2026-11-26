package models

import (
	"time"

	"github.com/google/uuid"
)

type DiscussionRole string

const (
	DiscussionRoleUser      DiscussionRole = "user"
	DiscussionRoleAssistant DiscussionRole = "assistant"
)

type DiscussionMessage struct {
	ID        uuid.UUID      `json:"id"`
	MatchID   uuid.UUID      `json:"match_id"`
	UserID    int            `json:"user_id"`
	ChatID    int            `json:"chat_id"`
	Role      DiscussionRole `json:"role"`
	Content   string         `json:"content"`
	Metadata  map[string]any `json:"metadata"`
	CreatedAt time.Time      `json:"created_at"`
}

type DiscussionState string

const (
	DiscussionStateNotStarted DiscussionState = "not_started"
	DiscussionStateOpen       DiscussionState = "open"
	DiscussionStateFinished   DiscussionState = "finished"
)

type Discussion struct {
	State    DiscussionState     `json:"state"`
	Messages []DiscussionMessage `json:"messages"`
}

type DiscussionReply struct {
	UserMessage      DiscussionMessage `json:"user_message"`
	AssistantMessage DiscussionMessage `json:"assistant_message"`
}

type DiscussionEventType string

const (
	DiscussionEventAccepted DiscussionEventType = "accepted"
	DiscussionEventDelta    DiscussionEventType = "delta"
	DiscussionEventDone     DiscussionEventType = "done"
)

type DiscussionStreamEvent struct {
	Type    DiscussionEventType `json:"type"`
	Message *DiscussionMessage  `json:"message,omitempty"`
	Text    string              `json:"text,omitempty"`
}
