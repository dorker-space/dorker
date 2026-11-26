package services_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/services"
	"dorker/internal/services/mocks"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type memoryDiscussionStore struct {
	mu       sync.Mutex
	messages []models.DiscussionMessage
}

func (s *memoryDiscussionStore) Save(_ context.Context, msg models.DiscussionMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.messages = append(s.messages, msg)

	return nil
}

func (s *memoryDiscussionStore) History(
	_ context.Context, matchID uuid.UUID, userID, chatID int,
) ([]models.DiscussionMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]models.DiscussionMessage, 0)

	for _, msg := range s.messages {
		if msg.MatchID == matchID && msg.UserID == userID && msg.ChatID == chatID {
			out = append(out, msg)
		}
	}

	return out, nil
}

func TestDiscussionServiceLifecycleStreamingAndLockRelease(t *testing.T) {
	store := &memoryDiscussionStore{}
	matches := mocks.NewMockMatchLookupRepository(t)
	model := mocks.NewMockDiscussionModel(t)
	profile := mocks.NewMockLegacyProfileSnapshot(t)
	classifier := mocks.NewMockProfileMaterialClassifier(t)
	logger := logmocks.NewMockLogger(t)

	_, err := services.NewDiscussionService(store, matches, model, profile, classifier, logger, services.DiscussionConfig{})
	require.ErrorIs(t, err, services.ErrInvalidDiscussionCfg)

	svc, err := services.NewDiscussionService(store, matches, model, profile, classifier, logger, services.DiscussionConfig{
		UserID:          7,
		ChatID:          7,
		HistoryMessages: 3,
		HistoryChars:    2000,
	})
	require.NoError(t, err)

	matchID := uuid.New()
	secretDebug := `{"eligibility":false}`
	job := models.Job{
		ID:          "job-1",
		Title:       "Go Developer",
		Description: "Build distributed services",
		Match: &models.MatchedJob{
			ID:              matchID,
			JobID:           "job-1",
			SuitabilityTier: models.Suitable,
			PipelineStatus:  models.Pending,
			Debug:           &secretDebug,
		},
	}

	matches.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(&job, nil).Maybe()

	// Before start: not_started, send/finish conflict.
	state, err := svc.GetDiscussion(t.Context(), matchID)
	require.NoError(t, err)
	assert.Equal(t, models.DiscussionStateNotStarted, state.State)
	assert.Empty(t, state.Messages)

	_, err = svc.SendMessage(t.Context(), matchID, "Hi")
	require.ErrorIs(t, err, services.ErrDiscussionConflict)

	err = svc.Finish(t.Context(), matchID)
	require.ErrorIs(t, err, services.ErrDiscussionConflict)

	// Start discussion and verify double start conflicts.
	profile.EXPECT().GetCV().Return(models.Material{ID: "profile.cv", Text: "Candidate in Ukraine"}, nil).Once()
	profile.EXPECT().GetPreferences().Return(models.Material{ID: "profile.search_preferences", Text: "Remote"}, nil).Once()
	classifier.EXPECT().Classify(t.Context(), job, profile).Return(&models.ApplicationPacket{
		JobID:     "job-1",
		MatchID:   matchID,
		Materials: []models.Material{{ID: "exp.1", Text: "Relevant Go experience"}},
	}, nil).Once()

	require.NoError(t, svc.Start(t.Context(), matchID))

	err = svc.Start(t.Context(), matchID)
	require.ErrorIs(t, err, services.ErrDiscussionConflict)

	state, err = svc.GetDiscussion(t.Context(), matchID)
	require.NoError(t, err)
	assert.Equal(t, models.DiscussionStateOpen, state.State)
	assert.Empty(t, state.Messages)

	// Verify context message excluded match.debug from prompt content while storing match_debug in metadata.
	assert.NotContains(t, store.messages[0].Content, "eligibility")
	assert.Contains(t, store.messages[0].Content, "Relevant Go experience")

	// Synchronous reply.
	model.EXPECT().Reply(t.Context(), mock.MatchedBy(func(items []services.DiscussionInputItem) bool {
		return len(items) == 2 && items[1].Content == "Hi"
	})).Return("Sync answer", map[string]any{"response_id": "r1"}, nil).Once()

	reply, err := svc.SendMessage(t.Context(), matchID, " Hi ")
	require.NoError(t, err)
	assert.Equal(t, "Hi", reply.UserMessage.Content)
	assert.Equal(t, "Sync answer", reply.AssistantMessage.Content)
	assert.Nil(t, reply.AssistantMessage.Metadata)

	// Streaming reply: accepted -> delta -> delta -> done.
	modelStream := mocks.NewMockDiscussionModelStream(t)
	finalAnswer := "Streamed answer"

	model.EXPECT().StreamReply(t.Context(), mock.Anything).Return(modelStream, nil).Once()
	modelStream.EXPECT().Next().Return(services.DiscussionModelEvent{Delta: "Streamed "}, true).Once()
	modelStream.EXPECT().Next().Return(services.DiscussionModelEvent{Delta: "answer"}, true).Once()
	modelStream.EXPECT().Next().Return(services.DiscussionModelEvent{Answer: &finalAnswer, Metadata: map[string]any{"response_id": "r2"}}, true).Once()
	modelStream.EXPECT().Next().Return(services.DiscussionModelEvent{}, false).Once()
	modelStream.EXPECT().Err().Return(nil).Once()
	modelStream.EXPECT().Close().Return(nil).Once()

	stream, err := svc.StreamMessage(t.Context(), matchID, "Again")
	require.NoError(t, err)

	var events []models.DiscussionStreamEvent

	for {
		ev, ok := stream.Next()
		if !ok {
			break
		}

		events = append(events, ev)
	}

	require.NoError(t, stream.Err())
	require.NoError(t, stream.Close())
	require.Len(t, events, 4)
	assert.Equal(t, models.DiscussionEventAccepted, events[0].Type)
	assert.Equal(t, models.DiscussionEventDelta, events[1].Type)
	assert.Equal(t, models.DiscussionEventDelta, events[2].Type)
	assert.Equal(t, models.DiscussionEventDone, events[3].Type)
	assert.Equal(t, "Streamed answer", events[3].Message.Content)

	// Closing an unstarted stream releases the turn lock so Finish succeeds immediately.
	unstartedStream, err := svc.StreamMessage(t.Context(), matchID, "Question before cancel")
	require.NoError(t, err)
	require.NoError(t, unstartedStream.Close())

	finishDone := make(chan error, 1)

	go func() {
		finishDone <- svc.Finish(t.Context(), matchID)
	}()

	select {
	case finishErr := <-finishDone:
		require.NoError(t, finishErr)
	case <-time.After(time.Second):
		t.Fatal("Finish deadlocked waiting for closed stream lock")
	}

	state, err = svc.GetDiscussion(t.Context(), matchID)
	require.NoError(t, err)
	assert.Equal(t, models.DiscussionStateFinished, state.State)
	assert.Len(t, state.Messages, 4)

	_, err = svc.SendMessage(t.Context(), matchID, "After finish")
	require.ErrorIs(t, err, services.ErrDiscussionConflict)
}

func TestDiscussionServiceSlidingWindowConfirmedMaterialsAndReplyFailure(t *testing.T) {
	store := &memoryDiscussionStore{}
	matches := mocks.NewMockMatchLookupRepository(t)
	model := mocks.NewMockDiscussionModel(t)
	profile := mocks.NewMockLegacyProfileSnapshot(t)
	classifier := mocks.NewMockProfileMaterialClassifier(t)
	logger := logmocks.NewMockLogger(t)

	svc, err := services.NewDiscussionService(store, matches, model, profile, classifier, logger, services.DiscussionConfig{
		UserID:          1,
		ChatID:          1,
		HistoryMessages: 3,
		HistoryChars:    2000,
	})
	require.NoError(t, err)

	matchID := uuid.New()
	job := models.Job{ID: "job-1", Match: &models.MatchedJob{ID: matchID, JobID: "job-1"}}
	matches.EXPECT().GetJobByMatchID(t.Context(), matchID).Return(&job, nil).Maybe()

	profile.EXPECT().GetCV().Return(models.Material{ID: "cv", Text: "Candidate CV"}, nil).Once()
	profile.EXPECT().GetPreferences().Return(models.Material{ID: "prefs", Text: "Remote"}, nil).Once()
	classifier.EXPECT().Classify(t.Context(), job, profile).Return(&models.ApplicationPacket{JobID: "job-1", MatchID: matchID}, nil).Once()

	require.NoError(t, svc.Start(t.Context(), matchID))

	// Seed a confirmed-material message and an older turn with raw output replay.
	require.NoError(t, store.Save(t.Context(), models.DiscussionMessage{
		ID:      uuid.New(),
		MatchID: matchID,
		UserID:  1,
		ChatID:  1,
		Role:    models.DiscussionRoleUser,
		Content: "I have three years of Go.",
		Metadata: map[string]any{
			"material": map[string]any{"id": "discussion.note", "text": "I have three years of Go."},
		},
	}))

	rawOutput := []map[string]any{
		{"type": "reasoning", "id": "rs_1", "encrypted_content": "enc"},
		{"type": "message", "id": "msg_1", "role": "assistant", "phase": "final_answer", "content": []any{}},
	}
	require.NoError(t, store.Save(t.Context(), models.DiscussionMessage{
		ID:       uuid.New(),
		MatchID:  matchID,
		UserID:   1,
		ChatID:   1,
		Role:     models.DiscussionRoleAssistant,
		Content:  "Noted.",
		Metadata: map[string]any{"output": rawOutput},
	}))

	// Another turn that will fit with the previous assistant? Window=3 messages:
	// Turn 1 (2 msgs) + Turn 2 (1 msg from current SendMessage) = 3 messages!
	// If we add an older turn first, Turn 0 gets evicted while confirmed_materials survives.
	model.EXPECT().Reply(t.Context(), mock.MatchedBy(func(items []services.DiscussionInputItem) bool {
		encoded, _ := json.Marshal(items)
		text := string(encoded)

		// Expect context (index 0), confirmed_materials (index 1), then Turn 1 (user + 2 raw output items), then current user.
		return len(items) == 6 &&
			items[0].Role == "user" &&
			items[1].Role == "user" &&
			items[2].Content == "I have three years of Go." &&
			items[3].RawItem["id"] == "rs_1" &&
			items[4].RawItem["id"] == "msg_1" &&
			items[5].Content == "Follow up" &&
			strings.Contains(text, "user_confirmed_application_materials")
	})).Return("", nil, errors.New("openai timeout")).Once()
	logger.EXPECT().Error("discussion provider failed", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Once()

	_, err = svc.SendMessage(t.Context(), matchID, "Follow up")

	var replyErr *services.DiscussionReplyError
	require.ErrorAs(t, err, &replyErr)
	assert.True(t, replyErr.Saved)

	// Verify the failed turn saved the user message without an assistant reply.
	state, err := svc.GetDiscussion(t.Context(), matchID)
	require.NoError(t, err)
	assert.Equal(t, "Follow up", state.Messages[len(state.Messages)-1].Content)
}
