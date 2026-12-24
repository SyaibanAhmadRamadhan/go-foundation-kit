package observability

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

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
	NewLog(LogConfig{ZerologHook: &remote})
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
