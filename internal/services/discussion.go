package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"dorker/internal/logger"
	"dorker/internal/models"

	"github.com/google/uuid"
)

const (
	defaultDiscussionHistoryMessages = 15
	defaultDiscussionHistoryChars    = 24000
	maxDiscussionMessageRunes        = 16000
	discussionKindContext            = "context"
	discussionKindAction             = "action"
	discussionActionFinish           = "finish"
)

// DiscussionRepository persists and queries per-match discussion histories.
type DiscussionRepository interface {
	Save(ctx context.Context, message models.DiscussionMessage) error
	History(ctx context.Context, matchID uuid.UUID, userID, chatID int) ([]models.DiscussionMessage, error)
}

// DiscussionInputItem represents either a role/content message or a replayed provider output item.
type DiscussionInputItem struct {
	Role    string
	Content string
	RawItem map[string]any
}

// DiscussionModelEvent represents one streaming chunk or final completion from DiscussionModel.
type DiscussionModelEvent struct {
	Delta    string
	Answer   *string
	Metadata map[string]any
}

// DiscussionModelStream yields streaming discussion events from the AI provider.
type DiscussionModelStream interface {
	Next() (DiscussionModelEvent, bool)
	Err() error
	Close() error
}

// DiscussionModel generates synchronous or streaming replies for discussion turns.
type DiscussionModel interface {
	Reply(ctx context.Context, messages []DiscussionInputItem) (string, map[string]any, error)
	StreamReply(ctx context.Context, messages []DiscussionInputItem) (DiscussionModelStream, error)
}

// DiscussionReplyStream streams accepted, delta, and done events for one discussion turn.
type DiscussionReplyStream interface {
	Next() (models.DiscussionStreamEvent, bool)
	Err() error
	Close() error
}

// DiscussionConfig configures owner scoping and sliding-window bounds for DiscussionService.
type DiscussionConfig struct {
	UserID          int
	ChatID          int
	HistoryMessages int
	HistoryChars    int
}

// DiscussionService owns discussion lifecycle state, history projection, turn serialization, and streaming.
type DiscussionService struct {
	repo            DiscussionRepository
	matches         MatchLookupRepository
	model           DiscussionModel
	profile         LegacyProfileSnapshot
	classifier      ProfileMaterialClassifier
	logger          logger.Logger
	userID          int
	chatID          int
	historyMessages int
	historyChars    int
	locks           *keyedMutex[uuid.UUID]
}

// NewDiscussionService constructs a DiscussionService scoped to the configured local owner/chat identity.
func NewDiscussionService(
	repo DiscussionRepository,
	matches MatchLookupRepository,
	model DiscussionModel,
	profile LegacyProfileSnapshot,
	classifier ProfileMaterialClassifier,
	logger logger.Logger,
	cfg DiscussionConfig,
) (*DiscussionService, error) {
	if repo == nil {
		return nil, ErrNilRepository
	}

	if matches == nil {
		return nil, ErrNilMatchRepository
	}

	if model == nil {
		return nil, ErrNilDiscussionModel
	}

	if profile == nil {
		return nil, ErrNilProfileSnapshot
	}

	if classifier == nil {
		return nil, ErrNilClassifier
	}

	if logger == nil {
		return nil, ErrNilLogger
	}

	if cfg.HistoryMessages == 0 {
		cfg.HistoryMessages = defaultDiscussionHistoryMessages
	}

	if cfg.HistoryChars == 0 {
		cfg.HistoryChars = defaultDiscussionHistoryChars
	}

	if cfg.UserID <= 0 || cfg.ChatID <= 0 || cfg.HistoryMessages <= 0 || cfg.HistoryChars <= 0 {
		return nil, ErrInvalidDiscussionCfg
	}

	return &DiscussionService{
		repo:            repo,
		matches:         matches,
		model:           model,
		profile:         profile,
		classifier:      classifier,
		logger:          logger,
		userID:          cfg.UserID,
		chatID:          cfg.ChatID,
		historyMessages: cfg.HistoryMessages,
		historyChars:    cfg.HistoryChars,
		locks:           newKeyedMutex[uuid.UUID](),
	}, nil
}

// GetDiscussion returns lifecycle state and visible chronological messages without acquiring a turn lock.
func (s *DiscussionService) GetDiscussion(
	ctx context.Context, matchID uuid.UUID,
) (*models.Discussion, error) {
	_, history, err := s.loadMatchHistory(ctx, matchID)
	if err != nil {
		return nil, err
	}

	visible := make([]models.DiscussionMessage, 0, len(history))
	for _, msg := range history {
		kind := metadataString(msg.Metadata, "kind")
		if kind == discussionKindContext || kind == discussionKindAction {
			continue
		}

		visible = append(visible, visibleDiscussionMessage(msg))
	}

	return &models.Discussion{
		State:    discussionState(history),
		Messages: visible,
	}, nil
}

// Start initializes a new discussion context once for matchID.
func (s *DiscussionService) Start(ctx context.Context, matchID uuid.UUID) error {
	unlock, err := s.locks.Acquire(ctx, matchID)
	if err != nil {
		return err
	}

	defer unlock()

	job, history, err := s.loadMatchHistory(ctx, matchID)
	if err != nil {
		return err
	}

	if len(history) > 0 {
		return fmt.Errorf("%w: discussion has already started and cannot reopen", ErrDiscussionConflict)
	}

	if job.Match == nil {
		return ErrJobMissingMatch
	}

	cv, err := s.profile.GetCV()
	if err != nil {
		return fmt.Errorf("load profile cv: %w", err)
	}

	prefs, err := s.profile.GetPreferences()
	if err != nil {
		return fmt.Errorf("load profile preferences: %w", err)
	}

	packet, err := s.classifier.Classify(ctx, *job, s.profile)
	if err != nil {
		return err
	}

	contextText, err := buildDiscussionContextJSON(*job, cv.Text, prefs.Text, packet.Materials)
	if err != nil {
		return err
	}

	msgID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate discussion message UUIDv7: %w", err)
	}

	return s.repo.Save(ctx, models.DiscussionMessage{
		ID:      msgID,
		MatchID: matchID,
		UserID:  s.userID,
		ChatID:  s.chatID,
		Role:    models.DiscussionRoleUser,
		Content: contextText,
		Metadata: map[string]any{
			"kind":               discussionKindContext,
			"application_packet": packet,
			"match_debug":        job.Match.Debug,
		},
		CreatedAt: time.Now().UTC(),
	})
}

// SendMessage persists a user message, requests a synchronous assistant reply, and persists the reply.
func (s *DiscussionService) SendMessage(
	ctx context.Context, matchID uuid.UUID, text string,
) (*models.DiscussionReply, error) {
	trimmed, err := validateDiscussionText(text)
	if err != nil {
		return nil, err
	}

	unlock, err := s.locks.Acquire(ctx, matchID)
	if err != nil {
		return nil, err
	}

	defer unlock()

	history, err := s.openHistory(ctx, matchID)
	if err != nil {
		return nil, err
	}

	userMsg, err := s.newUserMessage(matchID, trimmed)
	if err != nil {
		return nil, err
	}

	if err := s.repo.Save(ctx, userMsg); err != nil {
		return nil, err
	}

	history = append(history, userMsg)

	answer, metadata, err := s.model.Reply(ctx, s.buildInput(history))
	if err != nil {
		s.logger.Error("discussion provider failed", "match_id", matchID, "error", err)

		return nil, &DiscussionReplyError{Saved: true, Err: err}
	}

	if strings.TrimSpace(answer) == "" {
		s.logger.Error("discussion provider returned blank reply", "match_id", matchID)

		return nil, &DiscussionReplyError{Saved: true, Err: errors.New("blank assistant reply")}
	}

	assistantMsg, err := s.newAssistantMessage(matchID, answer, metadata)
	if err != nil {
		return nil, &DiscussionReplyError{Saved: true, Err: err}
	}

	if err := s.repo.Save(ctx, assistantMsg); err != nil {
		return nil, &DiscussionReplyError{Saved: true, Err: err}
	}

	return &models.DiscussionReply{
		UserMessage:      visibleDiscussionMessage(userMsg),
		AssistantMessage: visibleDiscussionMessage(assistantMsg),
	}, nil
}

// StreamMessage validates match state under a turn lock and transfers lock ownership to the returned stream.
func (s *DiscussionService) StreamMessage(
	ctx context.Context, matchID uuid.UUID, text string,
) (DiscussionReplyStream, error) {
	trimmed, err := validateDiscussionText(text)
	if err != nil {
		return nil, err
	}

	unlock, err := s.locks.Acquire(ctx, matchID)
	if err != nil {
		return nil, err
	}

	history, err := s.openHistory(ctx, matchID)
	if err != nil {
		unlock()

		return nil, err
	}

	return &discussionReplyStream{
		ctx:     ctx,
		service: s,
		matchID: matchID,
		text:    trimmed,
		history: history,
		unlock:  unlock,
	}, nil
}

// Finish marks an open discussion as terminally finished.
func (s *DiscussionService) Finish(ctx context.Context, matchID uuid.UUID) error {
	unlock, err := s.locks.Acquire(ctx, matchID)
	if err != nil {
		return err
	}

	defer unlock()

	if _, err := s.openHistory(ctx, matchID); err != nil {
		return err
	}

	msgID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate discussion message UUIDv7: %w", err)
	}

	return s.repo.Save(ctx, models.DiscussionMessage{
		ID:      msgID,
		MatchID: matchID,
		UserID:  s.userID,
		ChatID:  s.chatID,
		Role:    models.DiscussionRoleUser,
		Content: "Finish discussion",
		Metadata: map[string]any{
			"kind":   discussionKindAction,
			"action": discussionActionFinish,
		},
		CreatedAt: time.Now().UTC(),
	})
}

func (s *DiscussionService) loadMatchHistory(
	ctx context.Context, matchID uuid.UUID,
) (*models.Job, []models.DiscussionMessage, error) {
	job, err := s.matches.GetJobByMatchID(ctx, matchID)
	if err != nil {
		return nil, nil, err
	}

	if job == nil {
		return nil, nil, ErrMatchNotFound
	}

	history, err := s.repo.History(ctx, matchID, s.userID, s.chatID)
	if err != nil {
		return nil, nil, err
	}

	return job, history, nil
}

func (s *DiscussionService) openHistory(
	ctx context.Context, matchID uuid.UUID,
) ([]models.DiscussionMessage, error) {
	_, history, err := s.loadMatchHistory(ctx, matchID)
	if err != nil {
		return nil, err
	}

	if discussionState(history) != models.DiscussionStateOpen ||
		metadataString(history[0].Metadata, "kind") != discussionKindContext {
		return nil, fmt.Errorf("%w: discussion must be open for this operation", ErrDiscussionConflict)
	}

	return history, nil
}

func (s *DiscussionService) newUserMessage(
	matchID uuid.UUID, content string,
) (models.DiscussionMessage, error) {
	msgID, err := uuid.NewV7()
	if err != nil {
		return models.DiscussionMessage{}, fmt.Errorf("generate user message UUIDv7: %w", err)
	}

	return models.DiscussionMessage{
		ID:        msgID,
		MatchID:   matchID,
		UserID:    s.userID,
		ChatID:    s.chatID,
		Role:      models.DiscussionRoleUser,
		Content:   content,
		Metadata:  map[string]any{},
		CreatedAt: time.Now().UTC(),
	}, nil
}

func (s *DiscussionService) newAssistantMessage(
	matchID uuid.UUID, content string, metadata map[string]any,
) (models.DiscussionMessage, error) {
	msgID, err := uuid.NewV7()
	if err != nil {
		return models.DiscussionMessage{}, fmt.Errorf("generate assistant message UUIDv7: %w", err)
	}

	if metadata == nil {
		metadata = map[string]any{}
	}

	return models.DiscussionMessage{
		ID:        msgID,
		MatchID:   matchID,
		UserID:    s.userID,
		ChatID:    s.chatID,
		Role:      models.DiscussionRoleAssistant,
		Content:   content,
		Metadata:  metadata,
		CreatedAt: time.Now().UTC(),
	}, nil
}

func (s *DiscussionService) buildInput(history []models.DiscussionMessage) []DiscussionInputItem {
	items := []DiscussionInputItem{
		{Role: string(models.DiscussionRoleUser), Content: history[0].Content},
	}

	if confirmed := collectConfirmedMaterials(history); len(confirmed) > 0 {
		payload, err := json.Marshal(map[string]any{
			"user_confirmed_application_materials": confirmed,
		})
		if err == nil {
			items = append(items, DiscussionInputItem{
				Role:    string(models.DiscussionRoleUser),
				Content: string(payload),
			})
		}
	}

	turns := groupDiscussionTurns(history[1:])
	selected := s.selectDiscussionWindow(turns)

	for _, turn := range selected {
		for _, msg := range turn {
			items = appendTurnMessageItems(items, msg)
		}
	}

	return items
}

func (s *DiscussionService) selectDiscussionWindow(
	turns [][]models.DiscussionMessage,
) [][]models.DiscussionMessage {
	selected := make([][]models.DiscussionMessage, 0, len(turns))
	count := 0
	size := 0

	for i := len(turns) - 1; i >= 0; i-- {
		turn := turns[i]
		turnSize := discussionTurnSize(turn)

		if len(selected) > 0 && (count+len(turn) > s.historyMessages || size+turnSize > s.historyChars) {
			break
		}

		selected = append(selected, turn)
		count += len(turn)
		size += turnSize
	}

	slices.Reverse(selected)

	return selected
}

func collectConfirmedMaterials(history []models.DiscussionMessage) []any {
	confirmed := make([]any, 0)

	for _, msg := range history {
		if material, ok := msg.Metadata["material"]; ok && material != nil {
			confirmed = append(confirmed, material)
		}
	}

	return confirmed
}

func groupDiscussionTurns(messages []models.DiscussionMessage) [][]models.DiscussionMessage {
	turns := make([][]models.DiscussionMessage, 0)

	for _, msg := range messages {
		if metadataString(msg.Metadata, "kind") == discussionKindAction {
			continue
		}

		if msg.Role == models.DiscussionRoleUser {
			turns = append(turns, []models.DiscussionMessage{msg})
			continue
		}

		if len(turns) > 0 {
			last := len(turns) - 1
			turns[last] = append(turns[last], msg)
		}
	}

	return turns
}

func discussionTurnSize(turn []models.DiscussionMessage) int {
	total := 0

	for _, msg := range turn {
		outputLen := 2 // Matches Python len(json.dumps([])) == 2 when output is absent.

		if rawOutput, ok := msg.Metadata["output"]; ok && rawOutput != nil {
			if encoded, err := json.Marshal(rawOutput); err == nil {
				outputLen = len(encoded)
			}
		}

		total += len(msg.Content) + outputLen
	}

	return total
}

func appendTurnMessageItems(
	items []DiscussionInputItem, msg models.DiscussionMessage,
) []DiscussionInputItem {
	if msg.Role == models.DiscussionRoleAssistant {
		if rawItems := extractRawOutputItems(msg.Metadata); len(rawItems) > 0 {
			for _, rawItem := range rawItems {
				items = append(items, DiscussionInputItem{RawItem: rawItem})
			}

			return items
		}
	}

	return append(items, DiscussionInputItem{
		Role:    string(msg.Role),
		Content: msg.Content,
	})
}

func extractRawOutputItems(metadata map[string]any) []map[string]any {
	raw, ok := metadata["output"]
	if !ok || raw == nil {
		return nil
	}

	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		items := make([]map[string]any, 0, len(typed))
		for _, entry := range typed {
			if obj, ok := entry.(map[string]any); ok {
				items = append(items, obj)
			}
		}

		return items
	default:
		return nil
	}
}

type discussionReplyStream struct {
	ctx         context.Context
	service     *DiscussionService
	matchID     uuid.UUID
	text        string
	history     []models.DiscussionMessage
	modelStream DiscussionModelStream
	completed   *DiscussionModelEvent
	accepted    bool
	finished    bool
	err         error
	unlock      func()
	closeOnce   sync.Once
}

func (s *discussionReplyStream) Next() (models.DiscussionStreamEvent, bool) {
	if s.finished || s.err != nil {
		return models.DiscussionStreamEvent{}, false
	}

	if !s.accepted {
		return s.acceptUserMessage()
	}

	if s.modelStream == nil {
		stream, err := s.service.model.StreamReply(s.ctx, s.service.buildInput(s.history))
		if err != nil {
			s.service.logger.Error("discussion provider stream failed", "match_id", s.matchID, "error", err)
			s.err = &DiscussionReplyError{Saved: true, Err: err}
			_ = s.Close()

			return models.DiscussionStreamEvent{}, false
		}

		s.modelStream = stream
	}

	for {
		ev, ok := s.modelStream.Next()
		if !ok {
			break
		}

		if ev.Answer != nil {
			copied := ev
			s.completed = &copied
		}

		if ev.Delta != "" {
			return models.DiscussionStreamEvent{
				Type: models.DiscussionEventDelta,
				Text: ev.Delta,
			}, true
		}
	}

	return s.completeStream()
}

func (s *discussionReplyStream) acceptUserMessage() (models.DiscussionStreamEvent, bool) {
	userMsg, err := s.service.newUserMessage(s.matchID, s.text)
	if err != nil {
		s.err = err
		_ = s.Close()

		return models.DiscussionStreamEvent{}, false
	}

	if err := s.service.repo.Save(s.ctx, userMsg); err != nil {
		s.err = err
		_ = s.Close()

		return models.DiscussionStreamEvent{}, false
	}

	s.accepted = true
	s.history = append(s.history, userMsg)
	visible := visibleDiscussionMessage(userMsg)

	return models.DiscussionStreamEvent{
		Type:    models.DiscussionEventAccepted,
		Message: &visible,
	}, true
}

func (s *discussionReplyStream) completeStream() (models.DiscussionStreamEvent, bool) {
	defer func() { _ = s.Close() }()

	if err := s.modelStream.Err(); err != nil {
		s.service.logger.Error("discussion provider stream failed", "match_id", s.matchID, "error", err)
		s.err = &DiscussionReplyError{Saved: true, Err: err}

		return models.DiscussionStreamEvent{}, false
	}

	if s.completed == nil || s.completed.Answer == nil || strings.TrimSpace(*s.completed.Answer) == "" {
		s.service.logger.Error("discussion provider stream returned incomplete reply", "match_id", s.matchID)
		s.err = &DiscussionReplyError{Saved: true, Err: errors.New("incomplete stream reply")}

		return models.DiscussionStreamEvent{}, false
	}

	assistantMsg, err := s.service.newAssistantMessage(s.matchID, *s.completed.Answer, s.completed.Metadata)
	if err != nil {
		s.err = &DiscussionReplyError{Saved: true, Err: err}

		return models.DiscussionStreamEvent{}, false
	}

	if err := s.service.repo.Save(s.ctx, assistantMsg); err != nil {
		s.err = &DiscussionReplyError{Saved: true, Err: err}

		return models.DiscussionStreamEvent{}, false
	}

	s.finished = true
	visible := visibleDiscussionMessage(assistantMsg)

	return models.DiscussionStreamEvent{
		Type:    models.DiscussionEventDone,
		Message: &visible,
	}, true
}

func (s *discussionReplyStream) Err() error {
	return s.err
}

func (s *discussionReplyStream) Close() error {
	var closeErr error

	s.closeOnce.Do(func() {
		if s.modelStream != nil {
			closeErr = s.modelStream.Close()
		}

		if s.unlock != nil {
			s.unlock()
		}
	})

	return closeErr
}

type discussionContextJob struct {
	ID             string          `json:"id"`
	Title          string          `json:"title"`
	Location       *string         `json:"location"`
	Company        *models.Company `json:"company,omitempty"`
	EmploymentType *string         `json:"employment_type,omitempty"`
	Description    string          `json:"description"`
	Questions      []string        `json:"questions"`
	SalaryMin      *float64        `json:"salary_min"`
	SalaryMax      *float64        `json:"salary_max"`
	SalaryCurrency *string         `json:"salary_currency"`
	ATS            *string         `json:"ats,omitempty"`
	URL            *string         `json:"url,omitempty"`
	ApplyURL       *string         `json:"apply_url,omitempty"`
	PostedAt       *time.Time      `json:"posted_at,omitempty"`
	FetchedAt      *time.Time      `json:"fetched_at,omitempty"`
}

type discussionContextMatch struct {
	ID                       uuid.UUID              `json:"id"`
	JobID                    string                 `json:"job_id"`
	TechnicalCapabilityScore float64                `json:"technical_capability_score"`
	StrategicValueScore      float64                `json:"strategic_value_score"`
	SuitabilityTier          models.SuitabilityTier `json:"suitability_tier"`
	PipelineStatus           models.PipelineStatus  `json:"pipeline_status"`
	CreatedAt                *time.Time             `json:"created_at,omitempty"`
	UpdatedAt                *time.Time             `json:"updated_at,omitempty"`
	JobSummary               *models.JobAnalytics   `json:"job_summary,omitempty"`
	RejectionReason          *string                `json:"rejection_reason,omitempty"`
}

type discussionContextPayload struct {
	CandidateCV          string                 `json:"candidate_cv"`
	CandidatePreferences string                 `json:"candidate_preferences"`
	SelectedMaterials    []models.Material      `json:"selected_materials"`
	Job                  discussionContextJob   `json:"job"`
	JevAssessment        discussionContextMatch `json:"jev_assessment"`
}

func buildDiscussionContextJSON(
	job models.Job, cvText, prefsText string, materials []models.Material,
) (string, error) {
	if materials == nil {
		materials = []models.Material{}
	}

	payload := discussionContextPayload{
		CandidateCV:          cvText,
		CandidatePreferences: prefsText,
		SelectedMaterials:    materials,
		Job: discussionContextJob{
			ID: job.ID, Title: job.Title, Location: job.Location, Company: job.Company,
			EmploymentType: job.EmploymentType, Description: job.Description, Questions: job.Questions,
			SalaryMin: job.SalaryMin, SalaryMax: job.SalaryMax, SalaryCurrency: job.SalaryCurrency,
			ATS: job.ATS, URL: job.URL, ApplyURL: job.ApplyURL, PostedAt: job.PostedAt, FetchedAt: job.FetchedAt,
		},
		JevAssessment: discussionContextMatch{
			ID: job.Match.ID, JobID: job.Match.JobID,
			TechnicalCapabilityScore: job.Match.TechnicalCapabilityScore,
			StrategicValueScore:      job.Match.StrategicValueScore,
			SuitabilityTier:          job.Match.SuitabilityTier,
			PipelineStatus:           job.Match.PipelineStatus,
			CreatedAt:                job.Match.CreatedAt, UpdatedAt: job.Match.UpdatedAt,
			JobSummary: job.Match.JobSummary, RejectionReason: job.Match.RejectionReason,
		},
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode discussion context: %w", err)
	}

	return string(encoded), nil
}

func discussionState(history []models.DiscussionMessage) models.DiscussionState {
	if len(history) == 0 {
		return models.DiscussionStateNotStarted
	}

	for _, msg := range history {
		if metadataString(msg.Metadata, "action") == discussionActionFinish {
			return models.DiscussionStateFinished
		}
	}

	return models.DiscussionStateOpen
}

func visibleDiscussionMessage(msg models.DiscussionMessage) models.DiscussionMessage {
	msg.Metadata = nil

	return msg
}

func metadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}

	value, ok := metadata[key].(string)
	if !ok {
		return ""
	}

	return value
}

func validateDiscussionText(text string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > maxDiscussionMessageRunes {
		return "", ErrInvalidDiscussionMessage
	}

	return trimmed, nil
}
