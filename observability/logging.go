package observability

import (
	"context"
	"io"
	"os"
	"strings"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/internal/locallog"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel/trace"
)

// LogConfig contains configuration options for setting up structured logging.
type LogConfig struct {
	ZerologHook   io.Writer // Optional log sink (e.g., Kafka writer). If nil, logs won't be sent to external sinks.
	Level         string    // Log level: "info", "debug", "warn", "error", etc.
	Env           string    // Environment name: "production", "staging", "development", etc.
	ServiceName   string    // The name of the service emitting the logs.
	ZerologStdOut bool
}

// NewLog configures zerolog. With no sink or explicit stdout output, logs go to stderr.
func NewLog(cfg LogConfig) {
	buildZerolog(cfg)
	local := LocalLogger()
	local.Info().Str("env", cfg.Env).Str("service_name", cfg.ServiceName).
		Str("log_level", cfg.Level).Msg("logging initialized")
}

// LocalLogger writes directly to stderr for startup, shutdown, and sink diagnostics.
func LocalLogger() zerolog.Logger {
	return locallog.New()
}

func buildZerolog(cfg LogConfig) {
	hooks := make([]io.Writer, 0)
	if cfg.ZerologStdOut {
		hooks = append(hooks, os.Stdout)
	}
	if cfg.ZerologHook != nil {
		hooks = append(hooks, cfg.ZerologHook)
	}

	var output io.Writer = os.Stderr
	if len(hooks) > 0 {
		output = zerolog.MultiLevelWriter(hooks...)
	}
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	log.Logger = zerolog.New(output).Level(parseZerologLevel(cfg.Level)).With().
		Timestamp().
		Str("env", cfg.Env).
		Str("service_name", cfg.ServiceName).
		Logger()
}

// parseZerologLevel converts a string log level into a zerolog.Level.
// Defaults to zerolog.InfoLevel if level is unrecognized.
func parseZerologLevel(level string) zerolog.Level {
	switch strings.ToLower(level) {
	case "debug":
		return zerolog.DebugLevel
	case "warn":
		return zerolog.WarnLevel
	case "error":
		return zerolog.ErrorLevel
	case "fatal":
		return zerolog.FatalLevel
	default:
		return zerolog.InfoLevel
	}
}

// LogEvent returns a zerolog event enriched with trace, span, and request IDs from ctx.
//
// Example:
//
//	observability.LogEvent(ctx, zerolog.InfoLevel).Msg("some message")
func LogEvent(ctx context.Context, level zerolog.Level) *zerolog.Event {
	traceID := ""
	spanID := ""
	spanContext := trace.SpanContextFromContext(ctx)
	if spanContext.IsValid() {
		traceID = spanContext.TraceID().String()
		spanID = spanContext.SpanID().String()
	}

	requestID, ok := ctx.Value(reqID).(string)
	if !ok {
		requestID = ""
	}

	switch level {
	case zerolog.TraceLevel:
		return log.Trace().Str("trace_id", traceID).Str("span_id", spanID).Str("request_id", requestID)
	case zerolog.DebugLevel:
		return log.Debug().Str("trace_id", traceID).Str("span_id", spanID).Str("request_id", requestID)
	case zerolog.InfoLevel:
		return log.Info().Str("trace_id", traceID).Str("span_id", spanID).Str("request_id", requestID)
	case zerolog.WarnLevel:
		return log.Warn().Str("trace_id", traceID).Str("span_id", spanID).Str("request_id", requestID)
	case zerolog.ErrorLevel:
		return log.Error().Str("trace_id", traceID).Str("span_id", spanID).Str("request_id", requestID)
	case zerolog.FatalLevel:
		return log.Fatal().Str("trace_id", traceID).Str("span_id", spanID).Str("request_id", requestID)
	case zerolog.PanicLevel:
		return log.Panic().Str("trace_id", traceID).Str("span_id", spanID).Str("request_id", requestID)
	default:
		return log.Info().Str("trace_id", traceID).Str("span_id", spanID).Str("request_id", requestID)
	}
}

type requestID string

const reqID requestID = "request_id"

func SetRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, reqID, id)
}
