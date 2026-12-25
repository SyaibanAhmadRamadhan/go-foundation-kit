package timing

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestRecorderLog(t *testing.T) {
	var output bytes.Buffer
	originalLogger, originalTimeFormat := log.Logger, zerolog.TimeFieldFormat
	defer func() {
		log.Logger, zerolog.TimeFieldFormat = originalLogger, originalTimeFormat
	}()
	observability.NewLog(observability.LogConfig{Writer: &output, Level: "info"})
	output.Reset()

	r := Start()
	r.durations = map[string]time.Duration{"query": 1250 * time.Microsecond}
	r.AddCount("bytes", 42)
	ctx := observability.SetRequestID(t.Context(), "request-1")
	r.Log(ctx, zerolog.InfoLevel, "report timings", func(event *zerolog.Event) {
		event.Int("source_rows", 2)
	})

	var record struct {
		Message    string             `json:"message"`
		RequestID  string             `json:"request_id"`
		Total      *float64           `json:"total_ms"`
		Durations  map[string]float64 `json:"durations_ms"`
		Counts     map[string]int64   `json:"counts"`
		SourceRows int                `json:"source_rows"`
	}
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record.Message != "report timings" || record.RequestID != "request-1" ||
		record.Total == nil || record.Durations["query"] != 1.25 ||
		record.Counts["bytes"] != 42 || record.SourceRows != 2 {
		t.Errorf("unexpected log: %s", output.String())
	}

	output.Reset()
	var disabled *Recorder
	disabled.Log(ctx, zerolog.InfoLevel, "disabled")
	r.Log(ctx, zerolog.DebugLevel, "filtered", func(*zerolog.Event) {
		t.Error("fields callback ran for a filtered event")
	})
	if output.Len() != 0 {
		t.Errorf("unexpected output for disabled or filtered logs: %s", output.String())
	}
}
