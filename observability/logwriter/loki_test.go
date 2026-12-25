package logwriter

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel/trace"
)

func TestLokiWriterReceivesEventContext(t *testing.T) {
	originalLogger, originalTimeFormat := log.Logger, zerolog.TimeFieldFormat
	defer func() {
		log.Logger, zerolog.TimeFieldFormat = originalLogger, originalTimeFormat
	}()

	requests := make(chan LokiPayload, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload LokiPayload
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Errorf("decode Loki payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- payload
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	writer, shutdown := NewLokiWriter(t.Context(), LokiWriterConfig{
		Endpoint:      server.URL,
		OnlySink:      true,
		FlushInterval: time.Hour,
	})
	defer shutdown()
	observability.NewLog(observability.LogConfig{Writer: writer})

	span := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1},
		SpanID:  trace.SpanID{2},
	})
	ctx := trace.ContextWithSpanContext(t.Context(), span)
	ctx = observability.SetRequestID(ctx, "request-1")
	log.Info().Ctx(ctx).Msg("event context")
	shutdown()

	if len(requests) != 1 {
		t.Fatalf("got %d pushes, want 1", len(requests))
	}
	seen := false
	for _, stream := range (<-requests).Streams {
		for _, entry := range stream.Values {
			line := []byte(entry[1])
			var fields map[string]any
			if err := json.Unmarshal(line, &fields); err != nil {
				t.Fatal(err)
			}
			if fields["message"] != "event context" {
				continue
			}
			seen = true
			if fields["trace_id"] != span.TraceID().String() || fields["span_id"] != span.SpanID().String() ||
				fields["request_id"] != "request-1" {
				t.Errorf("missing context fields: %s", line)
			}
			for _, key := range []string{`"trace_id":`, `"span_id":`, `"request_id":`} {
				if got := bytes.Count(line, []byte(key)); got != 1 {
					t.Errorf("%s occurs %d times in %s, want 1", key, got, line)
				}
			}
		}
	}
	if !seen {
		t.Error("missing event with context")
	}
}

func TestLokiWriterFallsBackWhenPushFails(t *testing.T) {
	var fallback bytes.Buffer
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Loki unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	writer, shutdown := NewLokiWriter(t.Context(), LokiWriterConfig{
		Endpoint:       server.URL,
		OnlySink:       true,
		FallbackWriter: &fallback,
	})
	defer shutdown()
	line := `{"message": "preserve original JSON", "level":"warn"}` + "\n"
	if _, err := writer.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	shutdown()
	if got := fallback.String(); got != line {
		t.Errorf("fallback = %q, want %q", got, line)
	}
	afterClose := `{"message":"shutdown completed"}` + "\n"
	if _, err := writer.Write([]byte(afterClose)); err != nil {
		t.Fatal(err)
	}
	if got := fallback.String(); got != line+afterClose {
		t.Errorf("fallback after close = %q, want %q", got, line+afterClose)
	}
}

func TestLokiWriterFallsBackWhenQueueFull(t *testing.T) {
	var fallback bytes.Buffer
	writer := &lokiWriter{
		onlySink: true,
		lines:    make(chan string, 1),
		fallback: newFallbackOutput(&fallback),
	}
	writer.lines <- `{"message":"queued"}`
	line := `{"message":"queue overflow"}` + "\n"
	if _, err := writer.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	if got := fallback.String(); got != line {
		t.Errorf("fallback = %q, want %q", got, line)
	}
}

func TestLokiWriterDefaultQueueCapacity(t *testing.T) {
	writer, shutdown := NewLokiWriter(t.Context(), LokiWriterConfig{})
	defer shutdown()

	if got := cap(writer.lines); got != 1024 {
		t.Errorf("queue capacity = %d, want 1024", got)
	}
}

func TestLokiWriterGroupsEntriesByStream(t *testing.T) {
	lines := []string{
		`{"level":"info","method":"GET","message":"first"}`,
		`{"level":"info","method":"POST","message":"second"}`,
		`{"method":"GET","message":"third","level":"info"}`,
		`{"level":"info","method":"POST","message":"next batch"}`,
	}
	requests := make(chan LokiPayload, len(lines))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload LokiPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode Loki payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- payload
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	writer, shutdown := NewLokiWriter(t.Context(), LokiWriterConfig{
		Endpoint:         server.URL,
		ServiceNamespace: "test",
		ServiceName:      "service",
		StreamLabel:      []string{"method"},
		OnlySink:         true,
		BatchSize:        3,
		QueueCapacity:    int64(len(lines)),
		FlushInterval:    time.Hour,
	})
	defer shutdown()
	for _, line := range lines {
		if _, err := writer.Write([]byte(line)); err != nil {
			t.Fatalf("write log: %v", err)
		}
	}
	shutdown()

	if got := len(requests); got != 2 {
		t.Fatalf("got %d requests, want 2 (batch size and shutdown)", got)
	}
	first := <-requests
	if len(first.Streams) != 2 {
		t.Fatalf("got %d streams in first batch, want 2", len(first.Streams))
	}
	get, post := first.Streams[0], first.Streams[1]
	if get.Stream["method"] != "GET" || len(get.Values) != 2 ||
		get.Values[0][1] != lines[0] || get.Values[1][1] != lines[2] {
		t.Errorf("unexpected GET stream: %+v", get)
	}
	if post.Stream["method"] != "POST" || len(post.Values) != 1 || post.Values[0][1] != lines[1] {
		t.Errorf("unexpected POST stream: %+v", post)
	}
	second := <-requests
	if len(second.Streams) != 1 || second.Streams[0].Stream["method"] != "POST" ||
		len(second.Streams[0].Values) != 1 || second.Streams[0].Values[0][1] != lines[3] {
		t.Errorf("unexpected second batch: %+v", second)
	}
}

func TestLokiWriterOnlySink(t *testing.T) {
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	originalStdout := os.Stdout
	os.Stdout = stdout
	defer func() { os.Stdout = originalStdout }()

	for _, onlySink := range []bool{true, false} {
		line := `{"message":"sink only"}`
		if !onlySink {
			line = `{"message":"sink and console"}`
		}
		writer := &lokiWriter{onlySink: onlySink, lines: make(chan string, 1)}
		if _, err := writer.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
		if len(writer.lines) != 1 || <-writer.lines != line {
			t.Fatalf("log was not queued with OnlySink=%t", onlySink)
		}
	}

	output, err := os.ReadFile(stdout.Name())
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"message\":\"sink and console\"}\n"; string(output) != want {
		t.Errorf("stdout = %q, want %q", output, want)
	}
}
