package logwriter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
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

// LokiWriterConfig configures the Loki log writer.
type LokiWriterConfig struct {
	Username          string // Basic Auth username
	Password          string // Basic Auth password
	Endpoint          string // Loki push endpoint
	Env               string // Environment name (e.g., production)
	ServiceNamespace  string // Optional namespace for service name
	ServiceName       string // Name of the service
	ServiceInstanceID string // Unique instance ID (e.g., pod name)
	ServiceVersion    string // Deprecated: include version in the log and select it with StreamLabel if needed.
	OnlySink          bool   // If true, don't mirror logs to stdout.
	// FallbackWriter receives logs that couldn't be delivered. Defaults to stderr.
	FallbackWriter io.Writer
	// StreamLabel selects log fields to promote to stream labels. Nil adds no labels from log fields.
	StreamLabel []string

	BatchSize     int64         // Max logs per batch; defaults to 10 when non-positive.
	QueueCapacity int64         // Max queued logs; defaults to 1024 when non-positive.
	FlushInterval time.Duration // Flush interval; defaults to 15 seconds when non-positive.
}

// lokiWriter buffers log entries and pushes them to Loki in batches.
type lokiWriter struct {
	username          string
	password          string
	endpoint          string
	env               string
	serviceNamespace  string
	serviceName       string
	serviceInstanceID string
	onlySink          bool
	fallback          *fallbackOutput

	mu      sync.RWMutex
	done    chan struct{}
	lines   chan string
	closed  bool
	dropped atomic.Uint64
}

// NewLokiWriter starts the background batch flusher.
// It returns the writer and a shutdown function.
func NewLokiWriter(ctx context.Context, cfg LokiWriterConfig) (*lokiWriter, func()) {
	if cfg.QueueCapacity <= 0 {
		cfg.QueueCapacity = 1024
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 10
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 15 * time.Second
	}
	writer := &lokiWriter{
		username:          cfg.Username,
		password:          cfg.Password,
		endpoint:          cfg.Endpoint,
		env:               cfg.Env,
		serviceNamespace:  cfg.ServiceNamespace,
		serviceName:       cfg.ServiceName,
		serviceInstanceID: cfg.ServiceInstanceID,
		onlySink:          cfg.OnlySink,
		fallback:          newFallbackOutput(cfg.FallbackWriter),

		done:    make(chan struct{}),
		mu:      sync.RWMutex{},
		lines:   make(chan string, cfg.QueueCapacity),
		dropped: atomic.Uint64{},
	}

	// Start background sender
	go writer.run(ctx, slices.Clone(cfg.StreamLabel), cfg.FlushInterval, cfg.BatchSize)

	var closeOnce sync.Once
	return writer, func() {
		closeOnce.Do(func() {
			log.Info().Str("service_namespace", writer.serviceNamespace).Msg("shutting down Loki writer")
			writer.mu.Lock()
			writer.closed = true
			close(writer.lines)
			writer.mu.Unlock()
		})
		<-writer.done
	}
}

// Write queues a log message for the batch sender and optionally prints it to
// stdout. If the queue is full or closed, it writes to the fallback instead.
func (w *lokiWriter) Write(data []byte) (n int, err error) {
	line := string(bytes.TrimSuffix(data, []byte("\n")))

	w.mu.RLock()
	if w.closed {
		w.mu.RUnlock()
		if err := w.fallback.writeLine(line); err != nil {
			return 0, err
		}
		return len(data), nil
	}

	queued := false
	select {
	case w.lines <- line:
		queued = true
	default:
		w.dropped.Add(1)
	}
	w.mu.RUnlock()

	if !w.onlySink {
		// Write directly to stdout so the log cannot be routed back into this writer.
		fmt.Fprintln(os.Stdout, line)
	}
	if !queued {
		if err := w.fallback.writeLine(line); err != nil {
			return 0, err
		}
	}
	return len(data), nil
}

// run groups queued log entries by label set and flushes the batch.
func (w *lokiWriter) run(ctx context.Context, streamLabels []string, flushInterval time.Duration, batchSize int64) {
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
				fmt.Fprintf(os.Stderr, "Loki log writer (%s): invalid log JSON: %v\n", w.serviceName, err)
				_ = w.fallback.writeLine(line)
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

func (w *lokiWriter) labelsFor(payload map[string]any, streamLabels []string) map[string]string {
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

func (w *lokiWriter) flush(ctx context.Context, streams []LokiStream) {
	if dropped := w.dropped.Swap(0); dropped > 0 {
		fmt.Fprintf(os.Stderr, "Loki queue full, skipped remote delivery for %d log entries\n", dropped)
	}
	if len(streams) == 0 {
		return
	}

	if err := w.push(ctx, streams); err != nil {
		fmt.Fprintf(os.Stderr, "Loki log writer (%s): failed to send batch: %v\n", w.serviceName, err)
		for _, stream := range streams {
			for _, entry := range stream.Values {
				_ = w.fallback.writeLine(entry[1])
			}
		}
	}
}

func (w *lokiWriter) push(ctx context.Context, streams []LokiStream) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	body, err := json.Marshal(LokiPayload{Streams: streams})
	if err != nil {
		return fmt.Errorf("encode payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(w.username, w.password)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if err != nil {
			return fmt.Errorf("HTTP %d: read response: %w", resp.StatusCode, err)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(detail))
	}
	return nil
}
