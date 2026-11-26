package clients

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"dorker/internal/services"

	typesafe "go.dw1.io/typesafe-sdk-go"
)

const (
	defaultTypeSafeTimeout    = 90 * time.Second
	defaultTypeSafeMaxRetries = 3
)

// TypeSafeConfig configures construction of a TypeSafeClient.
type TypeSafeConfig struct {
	APIKey     string
	BaseURL    string
	Model      string
	Timeout    time.Duration
	MaxRetries *int
	HTTPClient *http.Client
}

// TypeSafeClient adapts go.dw1.io/typesafe-sdk-go to services.TypeSafeClient.
type TypeSafeClient struct {
	sdk *typesafe.Client
}

// NewTypeSafeClient constructs a TypeSafeClient from configuration and environment defaults.
func NewTypeSafeClient(cfg TypeSafeConfig) (*TypeSafeClient, error) {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = defaultTypeSafeTimeout
	}

	maxRetries := defaultTypeSafeMaxRetries
	if cfg.MaxRetries != nil {
		maxRetries = *cfg.MaxRetries
	}

	sdk, err := typesafe.NewClient(typesafe.Config{
		APIKey:       cfg.APIKey,
		BaseURL:      cfg.BaseURL,
		DefaultModel: cfg.Model,
		Timeout:      timeout,
		MaxRetries:   &maxRetries,
		HTTPClient:   cfg.HTTPClient,
	})
	if err != nil {
		return nil, fmt.Errorf("create typesafe SDK client: %w", err)
	}

	return &TypeSafeClient{sdk: sdk}, nil
}

// NewTypeSafeClientWithSDK wraps an already-constructed typesafe.Client.
func NewTypeSafeClientWithSDK(sdk *typesafe.Client) (*TypeSafeClient, error) {
	if sdk == nil {
		return nil, ErrNilTypeSafeSDK
	}

	return &TypeSafeClient{sdk: sdk}, nil
}

// CloseIdleConnections releases idle HTTP connections on the underlying SDK transport.
func (c *TypeSafeClient) CloseIdleConnections() {
	if c != nil && c.sdk != nil {
		c.sdk.CloseIdleConnections()
	}
}

// SystemOne evaluates typed questions via TypeSafe System One and maps answers back to service types.
func (c *TypeSafeClient) SystemOne(
	ctx context.Context, req services.SystemOneRequest,
) (*services.SystemOneResponse, error) {
	questions, scoreCounts, err := buildTypeSafeQuestions(req.Questions)
	if err != nil {
		return nil, err
	}

	var opts []typesafe.RequestOption

	if len(req.ExtraHeaders) > 0 {
		headers := make(http.Header, len(req.ExtraHeaders))
		for key, value := range req.ExtraHeaders {
			headers.Set(key, value)
		}

		opts = append(opts, typesafe.WithHeaders(headers))
	}

	resp, err := c.sdk.SystemOne(ctx, typesafe.SystemOneRequest{
		State:     req.State,
		Questions: questions,
	}, opts...)
	if err != nil {
		return nil, err
	}

	return mapTypeSafeResponse(resp, scoreCounts)
}

func buildTypeSafeQuestions(
	src map[string]services.SystemOneQuestion,
) (typesafe.Questions, map[string]int, error) {
	questions := make(typesafe.Questions, len(src))
	scoreCounts := make(map[string]int)

	for key, item := range src {
		switch {
		case item.Score != nil:
			criteria := make([]any, len(item.Score.Criteria))
			for i, entry := range item.Score.Criteria {
				criteria[i] = entry
			}

			scoreCounts[key] = len(item.Score.Criteria)
			questions[key] = typesafe.ScoreQuestion{
				Instructions: item.Score.Instructions,
				Criteria:     criteria,
			}
		case item.Noul != nil:
			var criteria *typesafe.NoulCriteria
			if item.Noul.Criteria != nil {
				criteria = &typesafe.NoulCriteria{
					True:  item.Noul.Criteria.True,
					False: item.Noul.Criteria.False,
				}
			}

			questions[key] = typesafe.NoulQuestion{
				Instructions: item.Noul.Instructions,
				Criteria:     criteria,
			}
		case item.Choice != nil:
			criteria := make(map[string]any, len(item.Choice.Criteria))
			for choiceKey, description := range item.Choice.Criteria {
				criteria[choiceKey] = description
			}

			questions[key] = typesafe.ChoiceQuestion{
				Instructions: item.Choice.Instructions,
				Criteria:     criteria,
			}
		default:
			return nil, nil, fmt.Errorf("question %q has no primitive defined", key)
		}
	}

	return questions, scoreCounts, nil
}

func mapTypeSafeResponse(
	resp *typesafe.SystemOneResponse, scoreCounts map[string]int,
) (*services.SystemOneResponse, error) {
	if resp == nil {
		return nil, fmt.Errorf("typesafe SDK returned nil response")
	}

	answers := make(map[string]services.SystemOneAnswer, len(resp.Answers))
	for key, ans := range resp.Answers {
		switch typed := ans.(type) {
		case *typesafe.ScoreAnswer:
			legendCount := len(typed.Legend)
			if legendCount == 0 {
				legendCount = scoreCounts[key]
			}

			answers[key] = services.SystemOneAnswer{
				Type:        services.SystemOneAnswerScore,
				Score:       typed.Score,
				LegendCount: legendCount,
			}
		case *typesafe.NoulAnswer:
			answers[key] = services.SystemOneAnswer{
				Type: services.SystemOneAnswerNoul,
				Noul: typed.Noul,
			}
		case *typesafe.ChoiceAnswer:
			answers[key] = services.SystemOneAnswer{
				Type:   services.SystemOneAnswerChoice,
				Choice: typed.Choice,
			}
		default:
			return nil, fmt.Errorf("unsupported typesafe answer type %T for %q", ans, key)
		}
	}

	rawDebug := string(resp.Response.Body)
	if rawDebug == "" {
		if encoded, err := json.Marshal(resp); err == nil {
			rawDebug = string(encoded)
		}
	}

	return &services.SystemOneResponse{
		Answers:  answers,
		RawDebug: rawDebug,
	}, nil
}
