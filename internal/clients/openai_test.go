package clients_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"dorker/internal/clients"
	"dorker/internal/models"
	"dorker/internal/services"

	"github.com/google/uuid"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestOpenAIClient(handler http.HandlerFunc) *openai.Client {
	client := openai.NewClient(
		option.WithAPIKey("test-openai-key"),
		option.WithBaseURL("http://openai.test/v1"),
		option.WithHTTPClient(inProcessHTTPClient(handler)),
		option.WithMaxRetries(0),
	)

	return &client
}

func TestOpenAIConstructorValidation(t *testing.T) {
	promptPath := filepath.Join(t.TempDir(), "prompt.md")
	require.NoError(t, os.WriteFile(promptPath, []byte("Master prompt"), 0o600))

	_, err := clients.NewOpenAIApplicationGenerator(nil, promptPath, "")
	require.ErrorIs(t, err, clients.ErrNilOpenAIClient)

	dummy := openai.NewClient(option.WithAPIKey("k"))
	_, err = clients.NewOpenAIApplicationGenerator(&dummy, "", "")
	require.ErrorIs(t, err, clients.ErrEmptyPromptPath)

	_, err = clients.NewOpenAIApplicationGenerator(&dummy, filepath.Join(t.TempDir(), "missing.md"), "")
	require.ErrorIs(t, err, os.ErrNotExist)

	_, err = clients.NewOpenAIDiscussionModel(nil, "")
	require.ErrorIs(t, err, clients.ErrNilOpenAIClient)

	_, err = clients.NewOpenAISummaryGenerator(nil, "")
	require.ErrorIs(t, err, clients.ErrNilOpenAIClient)
}

func TestOpenAIApplicationGeneratorSectionStrippingAndConfirmedMaterials(t *testing.T) {
	prompt := "Base instructions.\n<cover_letter_generation>Letter rules</cover_letter_generation>\n<questions_generation>Question rules</questions_generation>"
	promptPath := filepath.Join(t.TempDir(), "prompt.md")
	require.NoError(t, os.WriteFile(promptPath, []byte(prompt), 0o600))

	var lastRequest map[string]any

	openaiClient := newTestOpenAIClient(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/responses", r.URL.Path)

		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &lastRequest))

		inputItems := lastRequest["input"].([]any)
		devMsg := inputItems[0].(map[string]any)["content"].(string)

		w.Header().Set("Content-Type", "application/json")

		if schemaName := lastRequest["text"].(map[string]any)["format"].(map[string]any)["name"]; schemaName == "RequestedCoverletter" {
			assert.Contains(t, devMsg, "Letter rules")
			assert.NotContains(t, devMsg, "Question rules")

			_, _ = w.Write([]byte(`{
				"id": "resp_cl",
				"object": "response",
				"created_at": 1,
				"model": "gpt-6-luna",
				"status": "completed",
				"output": [{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"cover_letter\":\"Tailored letter\"}","annotations":[]}]}],
				"parallel_tool_calls": true,
				"temperature": 1,
				"top_p": 1,
				"tools": []
			}`))

			return
		}

		assert.Contains(t, devMsg, "Question rules")
		assert.NotContains(t, devMsg, "Letter rules")

		_, _ = w.Write([]byte(`{
			"id": "resp_q",
			"object": "response",
			"created_at": 1,
			"model": "gpt-6-luna",
			"status": "completed",
			"output": [{"id":"msg_2","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"questions\":[{\"question\":\"Why?\",\"answer\":\"Because.\"}]}","annotations":[]}]}],
			"parallel_tool_calls": true,
			"temperature": 1,
			"top_p": 1,
			"tools": []
		}`))
	})

	generator, err := clients.NewOpenAIApplicationGenerator(openaiClient, promptPath, "")
	require.NoError(t, err)

	confirmedDebug := `{"user_confirmed_materials":[{"id":"note.1","text":"Confirmed fact"}]}`
	matchID := uuid.New()
	job := models.Job{
		ID:          "job-1",
		Title:       "Go Engineer",
		Description: "Build services",
		Questions:   []string{"Why?"},
		Match: &models.MatchedJob{
			ID:              matchID,
			JobID:           "job-1",
			SuitabilityTier: models.Suitable,
			PipelineStatus:  models.Pending,
		},
		Application: &models.ApplicationPacket{
			JobID:     "job-1",
			MatchID:   matchID,
			Materials: []models.Material{{ID: "exp.1", Text: "Go experience"}},
			Debug:     &confirmedDebug,
		},
	}

	outCL, err := generator.GenerateSync(t.Context(), models.RequestedGeneration{CoverLetter: true}, job)
	require.NoError(t, err)
	require.NotNil(t, outCL.CoverLetter)
	assert.Equal(t, "Tailored letter", *outCL.CoverLetter)
	assert.Nil(t, outCL.Questions)
	require.NotNil(t, outCL.Debug)

	var debugMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(*outCL.Debug), &debugMap))
	_, hasOutputText := debugMap["output_text"]
	assert.False(t, hasOutputText)

	inputItems := lastRequest["input"].([]any)
	devContent := inputItems[0].(map[string]any)["content"].(string)
	userContent := inputItems[1].(map[string]any)["content"].(string)

	assert.Contains(t, devContent, "Go experience")
	assert.Contains(t, devContent, "Give these precedence")
	assert.Contains(t, userContent, "Confirmed fact")
	assert.NotContains(t, userContent, `"application":`)

	outQ, err := generator.GenerateSync(t.Context(), models.RequestedGeneration{Questions: true}, job)
	require.NoError(t, err)
	assert.Nil(t, outQ.CoverLetter)
	require.Len(t, outQ.Questions, 1)
	assert.Equal(t, "Why?", outQ.Questions[0].Question)
	require.NotNil(t, outQ.Questions[0].Answer)
	assert.Equal(t, "Because.", *outQ.Questions[0].Answer)
}

func TestOpenAIDiscussionModelReplyStreamAndRawReplay(t *testing.T) {
	var (
		capturedInput   []any
		capturedStore   any
		capturedInclude any
	)

	openaiClient := newTestOpenAIClient(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))

		capturedInput = payload["input"].([]any)
		capturedStore = payload["store"]
		capturedInclude = payload["include"]

		if stream, ok := payload["stream"].(bool); ok && stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
			_, _ = fmt.Fprint(w, `data: {"type":"response.output_text.delta","content_index":0,"delta":"Hel","item_id":"msg_1","logprobs":[],"output_index":0,"sequence_number":1}`+"\n\n")
			_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
			_, _ = fmt.Fprint(w, `data: {"type":"response.output_text.delta","content_index":0,"delta":"lo","item_id":"msg_1","logprobs":[],"output_index":0,"sequence_number":2}`+"\n\n")
			_, _ = fmt.Fprint(w, "event: response.completed\n")
			_, _ = fmt.Fprint(w, `data: {"type":"response.completed","sequence_number":3,"response":{"id":"resp_stream","object":"response","created_at":1,"model":"gpt-6-luna","status":"completed","output":[{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"enc"},{"id":"msg_1","type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"Hello","annotations":[]}]}],"parallel_tool_calls":true,"temperature":1,"top_p":1,"tools":[]}}`+"\n\n")

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "resp_sync",
			"object": "response",
			"created_at": 1,
			"model": "gpt-6-luna",
			"status": "completed",
			"output": [
				{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"enc"},
				{"id":"msg_1","type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"Sync answer","annotations":[]}]}
			],
			"parallel_tool_calls": true,
			"temperature": 1,
			"top_p": 1,
			"tools": []
		}`))
	})

	model, err := clients.NewOpenAIDiscussionModel(openaiClient, "")
	require.NoError(t, err)

	answer, meta, err := model.Reply(t.Context(), []services.DiscussionInputItem{
		{Role: "user", Content: "First question"},
		{RawItem: map[string]any{"type": "reasoning", "id": "rs_prev", "encrypted_content": "enc_prev"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "Sync answer", answer)
	assert.Equal(t, false, capturedStore)
	assert.Equal(t, []any{"reasoning.encrypted_content"}, capturedInclude)
	require.Len(t, capturedInput, 2)
	assert.Equal(t, "rs_prev", capturedInput[1].(map[string]any)["id"])
	assert.Equal(t, "resp_sync", meta["response_id"])
	assert.Len(t, meta["output"], 2)

	stream, err := model.StreamReply(t.Context(), []services.DiscussionInputItem{
		{Role: "user", Content: "Stream question"},
	})
	require.NoError(t, err)

	defer func() { _ = stream.Close() }()

	var events []services.DiscussionModelEvent

	for {
		ev, ok := stream.Next()
		if !ok {
			break
		}

		events = append(events, ev)
	}

	require.NoError(t, stream.Err())
	require.Len(t, events, 3)
	assert.Equal(t, "Hel", events[0].Delta)
	assert.Equal(t, "lo", events[1].Delta)
	require.NotNil(t, events[2].Answer)
	assert.Equal(t, "Hello", *events[2].Answer)
	assert.Equal(t, "resp_stream", events[2].Metadata["response_id"])
}

func TestOpenAISummaryGenerator(t *testing.T) {
	var capturedInput string

	openaiClient := newTestOpenAIClient(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))

		capturedInput = payload["input"].(string)
		assert.Equal(t, false, payload["store"])

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "resp_sum",
			"object": "response",
			"created_at": 1,
			"model": "gpt-6-luna",
			"status": "completed",
			"output": [{"id":"msg_s","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"summary\":\"Backend role.\",\"pros\":\"Distributed systems.\",\"cons\":\"On-call rotation.\"}","annotations":[]}]}],
			"parallel_tool_calls": true,
			"temperature": 1,
			"top_p": 1,
			"tools": []
		}`))
	})

	generator, err := clients.NewOpenAISummaryGenerator(openaiClient, "")
	require.NoError(t, err)

	loc := "Remote"
	analytics, err := generator.Generate(t.Context(), models.Job{
		ID:          "job-sum",
		Title:       "Backend Engineer",
		Location:    &loc,
		Description: "Work on Go microservices.",
	})
	require.NoError(t, err)
	assert.Equal(t, "Backend role.", analytics.Summary)
	assert.Equal(t, "Distributed systems.", analytics.Pros)
	assert.Equal(t, "On-call rotation.", analytics.Cons)
	assert.Contains(t, capturedInput, "Title: Backend Engineer\nLocation: Remote\nDescription:\nWork on Go microservices.")
}
