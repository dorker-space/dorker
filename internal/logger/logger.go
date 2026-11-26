package logger

import (
	"context"
	"errors"
	"log/slog"
)

// Constructor dependency errors.
var (
	ErrNilHandler = errors.New("slog handler cannot be nil")
	ErrNilLogger  = errors.New("slog logger cannot be nil")
)

// Logger is the structured logger injected into services, handlers, and repositories.
// Level reports the lowest enabled level so callers can skip expensive log payloads.
type Logger interface {
	Debug(msg string, args ...any)
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)

	DebugContext(ctx context.Context, msg string, args ...any)
	InfoContext(ctx context.Context, msg string, args ...any)
	WarnContext(ctx context.Context, msg string, args ...any)
	ErrorContext(ctx context.Context, msg string, args ...any)

	Level() slog.Level
	LevelContext(ctx context.Context) slog.Level
}

// SlogLogger adapts *slog.Logger to Logger.
type SlogLogger struct {
	logger *slog.Logger
}

var _ Logger = (*SlogLogger)(nil)

// New wraps handler in a slog logger. The handler owns formatting and filtering.
func New(handler slog.Handler) (*SlogLogger, error) {
	if handler == nil {
		return nil, ErrNilHandler
	}

	return &SlogLogger{logger: slog.New(handler)}, nil
}

// NewWithLogger wraps an existing slog logger.
func NewWithLogger(base *slog.Logger) (*SlogLogger, error) {
	if base == nil {
		return nil, ErrNilLogger
	}

	return &SlogLogger{logger: base}, nil
}

func (l *SlogLogger) Debug(msg string, args ...any) {
	l.logger.Debug(msg, args...)
}

func (l *SlogLogger) Info(msg string, args ...any) {
	l.logger.Info(msg, args...)
}

func (l *SlogLogger) Warn(msg string, args ...any) {
	l.logger.Warn(msg, args...)
}

func (l *SlogLogger) Error(msg string, args ...any) {
	l.logger.Error(msg, args...)
}

func (l *SlogLogger) DebugContext(ctx context.Context, msg string, args ...any) {
	l.logger.DebugContext(ctx, msg, args...)
}

func (l *SlogLogger) InfoContext(ctx context.Context, msg string, args ...any) {
	l.logger.InfoContext(ctx, msg, args...)
}

func (l *SlogLogger) WarnContext(ctx context.Context, msg string, args ...any) {
	l.logger.WarnContext(ctx, msg, args...)
}

func (l *SlogLogger) ErrorContext(ctx context.Context, msg string, args ...any) {
	l.logger.ErrorContext(ctx, msg, args...)
}

// Level reports the lowest standard level enabled without a request context.
func (l *SlogLogger) Level() slog.Level {
	return l.LevelContext(context.Background())
}

// LevelContext reports the lowest standard level enabled for ctx. It probes the
// handler because slog exposes "enabled at level" rather than a single threshold.
// If all four standard levels are disabled, it returns slog.LevelError + 1.
func (l *SlogLogger) LevelContext(ctx context.Context) slog.Level {
	for _, level := range []slog.Level{
		slog.LevelDebug,
		slog.LevelInfo,
		slog.LevelWarn,
		slog.LevelError,
	} {
		if l.logger.Enabled(ctx, level) {
			return level
		}
	}

	return slog.LevelError + 1
}
