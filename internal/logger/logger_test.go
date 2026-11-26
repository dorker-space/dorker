package logger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"dorker/internal/logger"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoggerConstructors(t *testing.T) {
	log, err := logger.New(nil)
	require.ErrorIs(t, err, logger.ErrNilHandler)
	assert.Nil(t, log)

	log, err = logger.NewWithLogger(nil)
	require.ErrorIs(t, err, logger.ErrNilLogger)
	assert.Nil(t, log)

	var output bytes.Buffer

	base := slog.New(slog.NewJSONHandler(&output, nil)).With("component", "test")
	log, err = logger.NewWithLogger(base)
	require.NoError(t, err)
	log.Info("initialized", "count", 3)

	var entry map[string]any
	require.NoError(t, json.Unmarshal(output.Bytes(), &entry))
	assert.Equal(t, "test", entry["component"])
	assert.Equal(t, float64(3), entry["count"])
}

func TestLoggerLevelTracksHandlerThreshold(t *testing.T) {
	var threshold slog.LevelVar

	log, err := logger.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: &threshold}))
	require.NoError(t, err)

	for _, tc := range []struct {
		threshold slog.Level
		expected  slog.Level
	}{
		{threshold: slog.LevelDebug, expected: slog.LevelDebug},
		{threshold: slog.LevelInfo, expected: slog.LevelInfo},
		{threshold: slog.LevelWarn, expected: slog.LevelWarn},
		{threshold: slog.LevelError, expected: slog.LevelError},
		{threshold: slog.LevelDebug - 1, expected: slog.LevelDebug},
		{threshold: slog.LevelInfo + 1, expected: slog.LevelWarn},
		{threshold: slog.LevelError + 1, expected: slog.LevelError + 1},
	} {
		t.Run(tc.threshold.String(), func(t *testing.T) {
			threshold.Set(tc.threshold)
			assert.Equal(t, tc.expected, log.Level())
			assert.Equal(t, tc.expected, log.LevelContext(t.Context()))
		})
	}
}

type minimumLevelKey struct{}

type contextHandler struct {
	slog.Handler
	contexts []context.Context
}

func (h *contextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if minimum, ok := ctx.Value(minimumLevelKey{}).(slog.Level); ok {
		return level >= minimum
	}

	return h.Handler.Enabled(ctx, level)
}

func (h *contextHandler) Handle(ctx context.Context, record slog.Record) error {
	h.contexts = append(h.contexts, ctx)

	return h.Handler.Handle(ctx, record)
}

func TestLoggerLevelContextAndFiltering(t *testing.T) {
	var output bytes.Buffer

	handler := &contextHandler{Handler: slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})}
	log, err := logger.New(handler)
	require.NoError(t, err)

	ctx := context.WithValue(t.Context(), minimumLevelKey{}, slog.LevelWarn)
	assert.Equal(t, slog.LevelDebug, log.Level())
	assert.Equal(t, slog.LevelWarn, log.LevelContext(ctx))

	log.InfoContext(ctx, "filtered")
	assert.Empty(t, output.String())
	assert.Empty(t, handler.contexts)

	log.WarnContext(ctx, "accepted")
	require.Len(t, handler.contexts, 1)
	assert.Equal(t, ctx, handler.contexts[0])
	assert.Contains(t, output.String(), "accepted")

	disabled := context.WithValue(ctx, minimumLevelKey{}, slog.LevelError+1)
	assert.Equal(t, slog.LevelError+1, log.LevelContext(disabled))
}

func TestLoggerMethodsForwardLevelsAttributesAndContexts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		level   slog.Level
		context bool
		write   func(context.Context, logger.Logger)
	}{
		{name: "Debug", level: slog.LevelDebug, write: func(_ context.Context, log logger.Logger) {
			log.Debug("entry", "count", 3)
		}},
		{name: "Info", level: slog.LevelInfo, write: func(_ context.Context, log logger.Logger) {
			log.Info("entry", "count", 3)
		}},
		{name: "Warn", level: slog.LevelWarn, write: func(_ context.Context, log logger.Logger) {
			log.Warn("entry", "count", 3)
		}},
		{name: "Error", level: slog.LevelError, write: func(_ context.Context, log logger.Logger) {
			log.Error("entry", "count", 3)
		}},
		{name: "DebugContext", level: slog.LevelDebug, context: true, write: func(ctx context.Context, log logger.Logger) {
			log.DebugContext(ctx, "entry", "count", 3)
		}},
		{name: "InfoContext", level: slog.LevelInfo, context: true, write: func(ctx context.Context, log logger.Logger) {
			log.InfoContext(ctx, "entry", "count", 3)
		}},
		{name: "WarnContext", level: slog.LevelWarn, context: true, write: func(ctx context.Context, log logger.Logger) {
			log.WarnContext(ctx, "entry", "count", 3)
		}},
		{name: "ErrorContext", level: slog.LevelError, context: true, write: func(ctx context.Context, log logger.Logger) {
			log.ErrorContext(ctx, "entry", "count", 3)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer

			handler := &contextHandler{Handler: slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})}
			log, err := logger.New(handler)
			require.NoError(t, err)

			tc.write(t.Context(), log)

			var entry map[string]any
			require.NoError(t, json.Unmarshal(output.Bytes(), &entry))
			assert.Equal(t, tc.level.String(), entry["level"])
			assert.Equal(t, "entry", entry["msg"])
			assert.Equal(t, float64(3), entry["count"])
			require.Len(t, handler.contexts, 1)

			if tc.context {
				assert.Equal(t, t.Context(), handler.contexts[0])
			}
		})
	}
}
