package handlers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dorker/internal/handlers"
	"dorker/internal/handlers/mocks"
	logmocks "dorker/internal/logger/mocks"
	"dorker/internal/models"
	"dorker/internal/services"
	serviceMocks "dorker/internal/services/mocks"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestDiscussionHandlerConstructorValidation(t *testing.T) {
	svc := mocks.NewMockDiscussionService(t)
	logger := logmocks.NewMockLogger(t)

	_, err := handlers.NewDiscussionHandler(nil, logger)
	require.ErrorIs(t, err, handlers.ErrNilService)

	_, err = handlers.NewDiscussionHandler(svc, nil)
	require.ErrorIs(t, err, handlers.ErrNilLogger)
}

func TestDiscussionHandlerLifecycleAndSyncReply(t *testing.T) {
	svc := mocks.NewMockDiscussionService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewDiscussionHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	matchID := uuid.New()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	userMsg := models.DiscussionMessage{
		ID: uuid.New(), MatchID: matchID, UserID: 7, ChatID: 7,
		Role: models.DiscussionRoleUser, Content: "Hello",
		Metadata: map[string]any{"internal": true}, CreatedAt: now,
	}
	assistantMsg := models.DiscussionMessage{
		ID: uuid.New(), MatchID: matchID, UserID: 7, ChatID: 7,
		Role: models.DiscussionRoleAssistant, Content: "Reply", CreatedAt: now,
	}

	svc.EXPECT().GetDiscussion(mock.Anything, matchID).Return(&models.Discussion{
		State:    models.DiscussionStateOpen,
		Messages: []models.DiscussionMessage{userMsg, assistantMsg},
	}, nil).Once()

	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/matches/"+matchID.String()+"/discussion", nil))
	require.Equal(t, http.StatusOK, getRec.Code)

	var discBody map[string]any
	require.NoError(t, json.Unmarshal(getRec.Body.Bytes(), &discBody))
	assert.Equal(t, "open", discBody["state"])

	msgs, ok := discBody["messages"].([]any)
	require.True(t, ok)
	require.Len(t, msgs, 2)

	firstMsg, ok := msgs[0].(map[string]any)
	require.True(t, ok)
	assert.Len(t, firstMsg, 4)
	assert.Contains(t, firstMsg, "id")
	assert.Contains(t, firstMsg, "role")
	assert.Contains(t, firstMsg, "content")
	assert.Contains(t, firstMsg, "created_at")

	svc.EXPECT().Start(mock.Anything, matchID).Return(nil).Once()

	startRec := httptest.NewRecorder()
	router.ServeHTTP(startRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/matches/"+matchID.String()+"/discussion/start", nil))
	assert.Equal(t, http.StatusNoContent, startRec.Code)

	svc.EXPECT().SendMessage(mock.Anything, matchID, "Hello").Return(&models.DiscussionReply{
		UserMessage:      userMsg,
		AssistantMessage: assistantMsg,
	}, nil).Once()

	sendRec := httptest.NewRecorder()
	router.ServeHTTP(sendRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPost,
		"/api/matches/"+matchID.String()+"/discussion/messages",
		bytes.NewBufferString(`{"text":"  Hello  "}`),
	))
	require.Equal(t, http.StatusOK, sendRec.Code)

	svc.EXPECT().Finish(mock.Anything, matchID).Return(nil).Once()

	finishRec := httptest.NewRecorder()
	router.ServeHTTP(finishRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/matches/"+matchID.String()+"/discussion/finish", nil))
	assert.Equal(t, http.StatusNoContent, finishRec.Code)

	// Conflict (409), ReplyError (502 with saved flag), and validation (422).
	svc.EXPECT().Start(mock.Anything, matchID).Return(fmt.Errorf("%w: discussion already started", services.ErrDiscussionConflict)).Once()

	conflictRec := httptest.NewRecorder()
	router.ServeHTTP(conflictRec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/matches/"+matchID.String()+"/discussion/start", nil))
	assert.Equal(t, http.StatusConflict, conflictRec.Code)
	assert.JSONEq(t, `{"detail":"discussion already started"}`, conflictRec.Body.String())

	svc.EXPECT().SendMessage(mock.Anything, matchID, "Hi").Return(nil, &services.DiscussionReplyError{Saved: true, Err: errors.New("timeout")}).Once()

	replyErrRec := httptest.NewRecorder()
	router.ServeHTTP(replyErrRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPost,
		"/api/matches/"+matchID.String()+"/discussion/messages",
		bytes.NewBufferString(`{"text":"Hi"}`),
	))
	assert.Equal(t, http.StatusBadGateway, replyErrRec.Code)
	assert.JSONEq(t, `{"detail":"Reply failed. Reload the discussion before retrying.","saved":true}`, replyErrRec.Body.String())

	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPost,
		"/api/matches/"+matchID.String()+"/discussion/messages",
		bytes.NewBufferString(`{"text":"Hi","extra":1}`),
	))
	assert.Equal(t, http.StatusUnprocessableEntity, badRec.Code)
}

func TestDiscussionHandlerNDJSONStreaming(t *testing.T) {
	svc := mocks.NewMockDiscussionService(t)
	logger := logmocks.NewMockLogger(t)

	handler, err := handlers.NewDiscussionHandler(svc, logger)
	require.NoError(t, err)

	router := mux.NewRouter()
	handler.RegisterRoutes(router)

	matchID := uuid.New()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	userMsg := models.DiscussionMessage{ID: uuid.New(), Role: models.DiscussionRoleUser, Content: "Hi", CreatedAt: now}
	assistantMsg := models.DiscussionMessage{ID: uuid.New(), Role: models.DiscussionRoleAssistant, Content: "Hello!", CreatedAt: now}

	stream1 := serviceMocks.NewMockDiscussionReplyStream(t)
	svc.EXPECT().StreamMessage(mock.Anything, matchID, "Hi").Return(stream1, nil).Once()
	stream1.EXPECT().Next().Return(models.DiscussionStreamEvent{Type: models.DiscussionEventAccepted, Message: &userMsg}, true).Once()
	stream1.EXPECT().Next().Return(models.DiscussionStreamEvent{Type: models.DiscussionEventDelta, Text: "Hello"}, true).Once()
	stream1.EXPECT().Next().Return(models.DiscussionStreamEvent{Type: models.DiscussionEventDelta, Text: "!"}, true).Once()
	stream1.EXPECT().Next().Return(models.DiscussionStreamEvent{Type: models.DiscussionEventDone, Message: &assistantMsg}, true).Once()
	stream1.EXPECT().Next().Return(models.DiscussionStreamEvent{}, false).Once()
	stream1.EXPECT().Err().Return(nil).Once()
	stream1.EXPECT().Close().Return(nil).Once()

	streamRec := httptest.NewRecorder()
	router.ServeHTTP(streamRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPost,
		"/api/matches/"+matchID.String()+"/discussion/stream",
		bytes.NewBufferString(`{"text":"  Hi  "}`),
	))
	require.Equal(t, http.StatusOK, streamRec.Code)
	assert.Equal(t, "application/x-ndjson", streamRec.Header().Get("Content-Type"))
	assert.Equal(t, "no-cache", streamRec.Header().Get("Cache-Control"))
	assert.Equal(t, "no", streamRec.Header().Get("X-Accel-Buffering"))

	lines := strings.Split(strings.TrimSpace(streamRec.Body.String()), "\n")
	require.Len(t, lines, 4)

	types := make([]string, 0, len(lines))

	for _, line := range lines {
		var ev map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &ev))
		eventType, _ := ev["type"].(string)
		types = append(types, eventType)
	}

	assert.Equal(t, []string{"accepted", "delta", "delta", "done"}, types)

	// Mid-stream error after acceptance emits terminal error event with saved=true.
	stream2 := serviceMocks.NewMockDiscussionReplyStream(t)
	svc.EXPECT().StreamMessage(mock.Anything, matchID, "Retry").Return(stream2, nil).Once()
	stream2.EXPECT().Next().Return(models.DiscussionStreamEvent{Type: models.DiscussionEventAccepted, Message: &userMsg}, true).Once()
	stream2.EXPECT().Next().Return(models.DiscussionStreamEvent{}, false).Once()
	stream2.EXPECT().Err().Return(&services.DiscussionReplyError{Saved: true, Err: errors.New("broken pipe")}).Once()
	stream2.EXPECT().Close().Return(nil).Once()

	failStreamRec := httptest.NewRecorder()
	router.ServeHTTP(failStreamRec, httptest.NewRequestWithContext(t.Context(),
		http.MethodPost,
		"/api/matches/"+matchID.String()+"/discussion/stream",
		bytes.NewBufferString(`{"text":"Retry"}`),
	))
	require.Equal(t, http.StatusOK, failStreamRec.Code)

	failLines := strings.Split(strings.TrimSpace(failStreamRec.Body.String()), "\n")
	require.Len(t, failLines, 2)
	assert.JSONEq(t, `{"type":"error","detail":"Reply failed. Reload the discussion before retrying.","saved":true}`, failLines[1])
}
