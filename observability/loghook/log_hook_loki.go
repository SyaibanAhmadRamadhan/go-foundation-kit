package loghook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// LokiPayload represents the payload structure required by Loki's push API.
type LokiPayload struct {
	Streams []LokiStream `json:"streams"`
}

// LokiStream holds a single stream's labels and the batched log entries.
type LokiStream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"` // [timestamp, log message]
}

// LokiHookConfig configures the Loki log hook.
type LokiHookConfig struct {
	Username          string // Basic Auth username
	Password          string // Basic Auth password
	Endpoint          string // Loki push endpoint
	Env               string // Environment name (e.g., production)
	ServiceNamespace  string // Optional namespace for service name
	ServiceName       string // Name of the service
	ServiceInstanceID string // Unique instance ID (e.g., pod name)
	ServiceVersion    string // Deprecated: include version in the log and select it with StreamLabel if needed.
	OnlySink          bool   // If true, application logs are sent only to Loki.
	// StreamLabel selects log fields to promote to stream labels. Nil adds no labels from log fields.
	StreamLabel []string

	BatchSize     int64         // Max logs per batch; defaults to 10 when non-positive.
	QueueCapacity int64         // Max queued logs; defaults to 1024 when non-positive.
	FlushInterval time.Duration // Flush interval; defaults to 15 seconds when non-positive.
}

// lokiHook buffers log entries and pushes them to Loki in batches.
type lokiHook struct {
	username          string
	password          string
	endpoint          string
	env               string
	serviceNamespace  string
	serviceName       string
	serviceInstanceID string
	onlySink          bool

	mu      sync.RWMutex
	done    chan struct{}
	lines   chan string
	closed  bool
	dropped atomic.Uint64
}

// NewLokiHook initializes the log hook and starts the background batch flusher.
// Returns the hook and a shutdown function.
func NewLokiHook(ctx context.Context, cfg LokiHookConfig) (*lokiHook, func()) {
	if cfg.QueueCapacity <= 0 {
		cfg.QueueCapacity = 1024
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 10
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 15 * time.Second
	}
	hook := &lokiHook{
		username:          cfg.Username,
		password:          cfg.Password,
		endpoint:          cfg.Endpoint,
		env:               cfg.Env,
		serviceNamespace:  cfg.ServiceNamespace,
		serviceName:       cfg.ServiceName,
		serviceInstanceID: cfg.ServiceInstanceID,
		onlySink:          cfg.OnlySink,

		done:    make(chan struct{}),
		mu:      sync.RWMutex{},
		lines:   make(chan string, cfg.QueueCapacity),
		dropped: atomic.Uint64{},
	}

	// Start background sender
	go hook.run(ctx, slices.Clone(cfg.StreamLabel), cfg.FlushInterval, cfg.BatchSize)

	return hook, func() {
		slog.Info("shutting down loki hook...",
			slog.String("env", hook.env),
			slog.String("service", hook.serviceName),
			slog.String("namespace", hook.serviceNamespace),
		)
		hook.mu.Lock()
		if !hook.closed {
			hook.closed = true
			close(hook.lines)
		}
		hook.mu.Unlock()
		<-hook.done
	}
}

// Write queues a log message for the batch sender and optionally prints it to stdout.
func (w *lokiHook) Write(data []byte) (n int, err error) {
	line := string(bytes.TrimSuffix(data, []byte("\n")))

	w.mu.RLock()
	if w.closed {
		w.mu.RUnlock()
		return 0, os.ErrClosed
	}

	select {
	case w.lines <- line:
	default:
		w.dropped.Add(1)
	}
	w.mu.RUnlock()

	if !w.onlySink {
		// Write directly to stdout so the log cannot be routed back into this hook.
		fmt.Fprintln(os.Stdout, line)
	}
	return len(data), nil
}

// run groups queued log entries by label set and flushes the batch.
func (w *lokiHook) run(ctx context.Context, streamLabels []string, flushInterval time.Duration, batchSize int64) {
	defer close(w.done)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	var streams []LokiStream
	streamIndexes := make(map[string]int)
	var entryCount int64
	flushBatch := func() {
		w.flush(ctx, streams)
		clear(streams)
		streams = streams[:0]
		clear(streamIndexes)
		entryCount = 0
	}

	for {
		select {
		case line, ok := <-w.lines:
			if !ok {
				flushBatch()
				return
			}

			var payload map[string]any
			if err := json.Unmarshal([]byte(line), &payload); err != nil {
				slog.Error("LokiLogWriter: failed to parse log JSON",
					slog.String("service", w.serviceName),
					slog.String("env", w.env),
					slog.Any("error", err),
					slog.String("raw", line),
				)
				continue
			}
			labels := w.labelsFor(payload, streamLabels)
			// JSON sorts map keys and can always encode map[string]string.
			encodedLabels, _ := json.Marshal(labels)
			key := string(encodedLabels)
			index, exists := streamIndexes[key]
			if !exists {
				index = len(streams)
				streamIndexes[key] = index
				streams = append(streams, LokiStream{Stream: labels})
			}

			entry := [2]string{strconv.FormatInt(time.Now().UnixNano(), 10), line}
			streams[index].Values = append(streams[index].Values, entry)
			entryCount++
			if entryCount >= batchSize {
				flushBatch()
			}
		case <-ticker.C:
			flushBatch()
		}
	}
}

func (w *lokiHook) labelsFor(payload map[string]any, streamLabels []string) map[string]string {
	labels := map[string]string{
		"instance":               w.serviceInstanceID,
		"deployment_environment": w.env,
		"level":                  fmt.Sprintf("%v", payload["level"]),
		"service_namespace":      w.serviceNamespace,
		"service_name":           w.serviceName,
	}

	// Log fields cannot override built-in labels.
	for _, k := range streamLabels {
		if _, exists := labels[k]; exists {
			continue
		}
		if v := payload[k]; v != nil {
			labels[k] = fmt.Sprintf("%v", v)
		}
	}
	return labels
}

// flush sends the current batch to Loki using HTTP POST with Basic Auth.
func (w *lokiHook) flush(ctx context.Context, streams []LokiStream) {
	if dropped := w.dropped.Swap(0); dropped > 0 {
		fmt.Fprintf(os.Stderr, "Loki queue full, dropped %d log entries\n", dropped)
	}
	if len(streams) == 0 {
		return
	}

	bodyReqStruct := LokiPayload{
		Streams: streams,
	}

	body, err := json.Marshal(bodyReqStruct)
	if err != nil {
		slog.Error("LokiLogWriter: failed to marshal body loki JSON",
			slog.String("service", w.serviceName),
			slog.String("env", w.env),
			slog.Any("error", err),
			slog.Any("raw", bodyReqStruct),
		)
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.endpoint, bytes.NewReader(body))
	if err != nil {
		slog.Error("LokiLogWriter: failed to create new http request loki",
			slog.String("service", w.serviceName),
			slog.String("env", w.env),
			slog.Any("error", err),
			slog.String("raw", string(body)),
		)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(w.username, w.password)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		slog.Error("LokiLogWriter: failed to send http request loki",
			slog.String("service", w.serviceName),
			slog.String("env", w.env),
			slog.Any("error", err),
			slog.String("raw", string(body)),
		)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode > 299 {
		bytes, err := io.ReadAll(resp.Body)
		if err != nil {
			slog.Error("LokiLogWriter: failed to read response body",
				slog.String("service", w.serviceName),
				slog.String("env", w.env),
				slog.Any("error", err),
			)
			return
		}
		fmt.Println(string(bytes))
	}
}
