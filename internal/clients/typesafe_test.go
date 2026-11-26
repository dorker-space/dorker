package clients_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"dorker/internal/clients"
	"dorker/internal/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func inProcessHTTPClient(handler http.HandlerFunc) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if err := req.Context().Err(); err != nil {
				return nil, err
			}

			rec := httptest.NewRecorder()
			handler(rec, req)

			return rec.Result(), nil
		}),
	}
}

func TestTypeSafeClientConstructors(t *testing.T) {
	t.Setenv("TYPESAFE_API_KEY", "")

	_, err := clients.NewTypeSafeClient(clients.TypeSafeConfig{})
	require.Error(t, err)

	_, err = clients.NewTypeSafeClientWithSDK(nil)
	require.ErrorIs(t, err, clients.ErrNilTypeSafeSDK)
}

func TestTypeSafeClientSystemOneMappingAndExtraHeaders(t *testing.T) {
	var (
		capturedHeader string
		capturedBody   map[string]any
	)

	httpClient := inProcessHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/v1/systemone", r.URL.Path)
		assert.Equal(t, "Bearer test-typesafe-key", r.Header.Get("Authorization"))

		capturedHeader = r.Header.Get("TypeSafe-Danger-Zone-Long-Context")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &capturedBody))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "jev-1.14.0",
			"answers": {
				"tech": {
					"type": "score",
					"score": 3.5,
					"confidence": 0.9,
					"legend": {"0": "Zero", "1": "One", "2": "Two", "3": "Three", "4": "Four"},
					"probabilities": {"0": 0.0, "1": 0.0, "2": 0.1, "3": 0.3, "4": 0.6}
				},
				"loc": {
					"type": "noul",
					"noul": 0.12
				},
				"letter": {
					"type": "choice",
					"choice": "profile.cover_letters.letter.backend",
					"confidence": 0.88,
					"probabilities": {"profile.cover_letters.letter.backend": 0.88, "profile.cover_letters.letter.infra": 0.12}
				}
			},
			"usage": {"input_tokens": 100, "output_tokens": 0}
		}`))
	})

	retries := 0
	client, err := clients.NewTypeSafeClient(clients.TypeSafeConfig{
		APIKey:     "test-typesafe-key",
		BaseURL:    "http://typesafe.test",
		Model:      "jev-1.14.0",
		MaxRetries: &retries,
		HTTPClient: httpClient,
	})
	require.NoError(t, err)

	defer client.CloseIdleConnections()

	resp, err := client.SystemOne(t.Context(), services.SystemOneRequest{
		State: "candidate + job state",
		Questions: map[string]services.SystemOneQuestion{
			"tech": {
				Score: &services.SystemOneScoreQuestion{
					Instructions: "Rate tech",
					Criteria:     []string{"0", "1", "2", "3", "4"},
				},
			},
			"loc": {
				Noul: &services.SystemOneNoulQuestion{
					Instructions: "Prohibited?",
					Criteria: &services.SystemOneNoulCriteria{
						True:  "Yes",
						False: "No",
					},
				},
			},
			"letter": {
				Choice: &services.SystemOneChoiceQuestion{
					Instructions: "Pick letter",
					Criteria: map[string]string{
						"profile.cover_letters.letter.backend": "Backend",
						"profile.cover_letters.letter.infra":   "Infra",
					},
				},
			},
		},
		ExtraHeaders: map[string]string{
			"TypeSafe-Danger-Zone-Long-Context": "true",
		},
	})
	require.NoError(t, err)

	assert.Equal(t, "true", capturedHeader)
	assert.Equal(t, "jev-1.14.0", capturedBody["model"])
	assert.Equal(t, "candidate + job state", capturedBody["state"])
	assert.Contains(t, resp.RawDebug, "jev-1.14.0")

	assert.Equal(t, services.SystemOneAnswerScore, resp.Answers["tech"].Type)
	assert.InDelta(t, 3.5, resp.Answers["tech"].Score, 0.0001)
	assert.Equal(t, 5, resp.Answers["tech"].LegendCount)

	assert.Equal(t, services.SystemOneAnswerNoul, resp.Answers["loc"].Type)
	assert.InDelta(t, 0.12, resp.Answers["loc"].Noul, 0.0001)

	assert.Equal(t, services.SystemOneAnswerChoice, resp.Answers["letter"].Type)
	assert.Equal(t, "profile.cover_letters.letter.backend", resp.Answers["letter"].Choice)
}

func TestTypeSafeClientRetriesTransient503AndRespectsCancellation(t *testing.T) {
	var attempts atomic.Int32

	retryHTTP := inProcessHTTPClient(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After-Ms", "10")
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"jev-latest","answers":{"ok":{"type":"noul","noul":0.9}},"usage":{"input_tokens":10,"output_tokens":0}}`))
	})

	retries := 2
	client, err := clients.NewTypeSafeClient(clients.TypeSafeConfig{
		APIKey:     "test-key",
		BaseURL:    "http://typesafe.test",
		MaxRetries: &retries,
		HTTPClient: retryHTTP,
	})
	require.NoError(t, err)

	resp, err := client.SystemOne(t.Context(), services.SystemOneRequest{
		State: "state",
		Questions: map[string]services.SystemOneQuestion{
			"ok": {Noul: &services.SystemOneNoulQuestion{Instructions: "Ok?"}},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), attempts.Load())
	assert.InDelta(t, 0.9, resp.Answers["ok"].Noul, 0.0001)

	cancelHTTP := inProcessHTTPClient(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	})

	cancelClient, err := clients.NewTypeSafeClient(clients.TypeSafeConfig{
		APIKey:     "test-key",
		BaseURL:    "http://typesafe.test",
		MaxRetries: &retries,
		HTTPClient: cancelHTTP,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	_, err = cancelClient.SystemOne(ctx, services.SystemOneRequest{
		State: "state",
		Questions: map[string]services.SystemOneQuestion{
			"ok": {Noul: &services.SystemOneNoulQuestion{Instructions: "Ok?"}},
		},
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
