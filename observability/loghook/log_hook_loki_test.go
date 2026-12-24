package loghook

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestLokiHookFallsBackWhenPushFails(t *testing.T) {
	var fallback bytes.Buffer
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Loki unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	hook, shutdown := NewLokiHook(t.Context(), LokiHookConfig{
		Endpoint:       server.URL,
		OnlySink:       true,
		FallbackWriter: &fallback,
	})
	defer shutdown()
	line := `{"message": "preserve original JSON", "level":"warn"}` + "\n"
	if _, err := hook.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	shutdown()
	if got := fallback.String(); got != line {
		t.Errorf("fallback = %q, want %q", got, line)
	}
	afterClose := `{"message":"shutdown completed"}` + "\n"
	if _, err := hook.Write([]byte(afterClose)); err != nil {
		t.Fatal(err)
	}
	if got := fallback.String(); got != line+afterClose {
		t.Errorf("fallback after close = %q, want %q", got, line+afterClose)
	}
}

func TestLokiHookFallsBackWhenQueueFull(t *testing.T) {
	var fallback bytes.Buffer
	hook := &lokiHook{
		onlySink: true,
		lines:    make(chan string, 1),
		fallback: newFallbackOutput(&fallback),
	}
	hook.lines <- `{"message":"queued"}`
	line := `{"message":"queue overflow"}` + "\n"
	if _, err := hook.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	if got := fallback.String(); got != line {
		t.Errorf("fallback = %q, want %q", got, line)
	}
}

func TestLokiHookDefaultQueueCapacity(t *testing.T) {
	hook, shutdown := NewLokiHook(t.Context(), LokiHookConfig{})
	defer shutdown()

	if got := cap(hook.lines); got != 1024 {
		t.Errorf("queue capacity = %d, want 1024", got)
	}
}

func TestLokiHookGroupsEntriesByStream(t *testing.T) {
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

	hook, shutdown := NewLokiHook(t.Context(), LokiHookConfig{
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
		if _, err := hook.Write([]byte(line)); err != nil {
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

func TestLokiHookOnlySink(t *testing.T) {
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
		hook := &lokiHook{onlySink: onlySink, lines: make(chan string, 1)}
		if _, err := hook.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
		if len(hook.lines) != 1 || <-hook.lines != line {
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
