package observability

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestNewLogRunsContextAndCustomHooks(t *testing.T) {
	originalLogger, originalTimeFormat := log.Logger, zerolog.TimeFieldFormat
	defer func() {
		log.Logger, zerolog.TimeFieldFormat = originalLogger, originalTimeFormat
	}()

	var output bytes.Buffer
	NewLog(LogConfig{
		Writer:      &output,
		ServiceName: "reports",
		Hook: zerolog.HookFunc(func(event *zerolog.Event, _ zerolog.Level, _ string) {
			event.Bool("custom_hook", true)
		}),
	})
	output.Reset()

	ctx := SetRequestID(t.Context(), "request-1")
	log.Info().Ctx(ctx).Str("tenant_id", "tenant-1").Int("rows", 42).Msg("report finished")

	var got map[string]any
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["tenant_id"] != "tenant-1" || got["rows"] != float64(42) || got["custom_hook"] != true ||
		got["request_id"] != "request-1" || got["service_name"] != "reports" {
		t.Errorf("unexpected log fields: %v", got)
	}
}

func TestNewLogUsesStderrWithoutSink(t *testing.T) {
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	originalStderr, originalLogger, originalTimeFormat := os.Stderr, log.Logger, zerolog.TimeFieldFormat
	os.Stderr = stderr
	defer func() {
		os.Stderr, log.Logger, zerolog.TimeFieldFormat = originalStderr, originalLogger, originalTimeFormat
	}()

	var remote bytes.Buffer
	NewLog(LogConfig{Writer: &remote})
	log.Info().Msg("remote event")
	NewLog(LogConfig{})
	log.Info().Msg("no sink event")

	if got := remote.String(); !strings.Contains(got, "remote event") ||
		strings.Contains(got, "no sink") || !strings.Contains(got, "logging initialized") {
		t.Errorf("unexpected remote output: %s", got)
	}
	output, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatal(err)
	}
	if got := string(output); !strings.Contains(got, "logging initialized") ||
		!strings.Contains(got, "no sink event") || strings.Contains(got, "remote event") {
		t.Errorf("unexpected stderr output: %s", got)
	}
}
