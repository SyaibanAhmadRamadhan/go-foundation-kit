package observability

import (
	"context"
	"io"
	"os"
	"strings"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability/internal/logcontext"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// LogConfig contains configuration options for setting up structured logging.
type LogConfig struct {
	Writer        io.Writer    // Optional destination for serialized log events.
	Hook          zerolog.Hook // Optional event hook, run before writing.
	Level         string       // Log level: "info", "debug", "warn", "error", etc.
	Env           string       // Environment name: "production", "staging", "development", etc.
	ServiceName   string       // The name of the service emitting the logs.
	ZerologStdOut bool
}

// NewLog configures zerolog and attaches a hook that extracts IDs from events
// created with .Ctx(ctx). With no sink or explicit stdout output, logs go to stderr.
func NewLog(cfg LogConfig) {
	buildZerolog(cfg)
	log.Info().Str("log_level", cfg.Level).Msg("logging initialized")
}

func buildZerolog(cfg LogConfig) {
	writers := make([]io.Writer, 0, 2)
	if cfg.ZerologStdOut {
		writers = append(writers, os.Stdout)
	}
	if cfg.Writer != nil {
		writers = append(writers, cfg.Writer)
	}

	var output io.Writer = os.Stderr
	if len(writers) > 0 {
		output = zerolog.MultiLevelWriter(writers...)
	}
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	logger := zerolog.New(output).Level(parseZerologLevel(cfg.Level)).With().
		Timestamp().
		Str("env", cfg.Env).
		Str("service_name", cfg.ServiceName).
		Logger()
	logger = logger.Hook(logcontext.Hook{})
	if cfg.Hook != nil {
		logger = logger.Hook(cfg.Hook)
	}
	log.Logger = logger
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

func SetRequestID(ctx context.Context, id string) context.Context {
	return logcontext.WithRequestID(ctx, id)
}
