package logwriter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/segmentio/kafka-go"
)

// KafkaWriterConfig configures the producer and metadata for Kafka logs.
type KafkaWriterConfig struct {
	Writer            *kafka.Writer // Kafka producer configured with the log topic; owned by KafkaWriter.
	Env               string        // Current environment (e.g., "production", "staging", "development").
	ServiceNamespace  string        // Optional namespace for service name.
	ServiceName       string        // Name of the service generating logs.
	ServiceInstanceID string        // Unique instance ID (e.g., pod name).
	ServiceVersion    string        // Application version.
	OnlySink          bool          // If true, don't mirror logs to stdout.
	// FallbackWriter receives logs that couldn't be delivered. Defaults to stderr.
	FallbackWriter io.Writer

	BatchSize     int64         // Max logs per batch; defaults to 10 when non-positive.
	QueueCapacity int64         // Max queued logs; defaults to 1024 when non-positive.
	FlushInterval time.Duration // Flush interval; defaults to 3 seconds when non-positive.
}

// KafkaWriter queues log entries for delivery to Kafka. Create it with
// NewKafkaWriter and call Close to flush the queue and close the producer.
type KafkaWriter struct {
	config    KafkaWriterConfig
	mu        sync.Mutex
	lines     chan string
	done      chan struct{}
	closed    bool
	dropped   atomic.Uint64
	closeOnce sync.Once
	closeErr  error
	fallback  *fallbackOutput
}

const (
	defaultKafkaQueueCapacity = 1024
	defaultKafkaBatchSize     = 10
	defaultKafkaFlushInterval = 3 * time.Second
)

// NewKafkaWriter starts the background sender. Pass a producer that has not been used yet.
func NewKafkaWriter(cfg KafkaWriterConfig) (*KafkaWriter, error) {
	if cfg.Writer == nil {
		return nil, errors.New("Kafka log writer requires a producer")
	}
	if cfg.QueueCapacity <= 0 {
		cfg.QueueCapacity = defaultKafkaQueueCapacity
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = defaultKafkaBatchSize
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = defaultKafkaFlushInterval
	}
	writer := &KafkaWriter{
		config:   cfg,
		lines:    make(chan string, cfg.QueueCapacity),
		done:     make(chan struct{}),
		fallback: newFallbackOutput(cfg.FallbackWriter),
	}
	if completion := cfg.Writer.Completion; cfg.Writer.Async || completion != nil {
		cfg.Writer.Completion = func(messages []kafka.Message, err error) {
			if cfg.Writer.Async && err != nil {
				writer.fallbackBatch(messages, err)
			}
			if completion != nil {
				for i := range messages {
					if _, ok := messages[i].WriterData.(kafkaFallbackLine); ok {
						messages[i].WriterData = nil
					}
				}
				completion(messages, err)
			}
		}
	}
	go writer.run()
	return writer, nil
}

// Write queues a JSON log entry and optionally prints it to stdout.
// If the queue is full or closed, it writes the entry to the fallback instead.
func (w *KafkaWriter) Write(p []byte) (int, error) {
	line := string(bytes.TrimSuffix(p, []byte("\n")))

	w.mu.Lock()
	if w.lines == nil {
		w.mu.Unlock()
		return 0, errors.New("Kafka log writer must be initialized with NewKafkaWriter")
	}
	if w.closed {
		w.mu.Unlock()
		if err := w.fallback.writeLine(line); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	queued := false
	select {
	case w.lines <- line:
		queued = true
	default:
		w.dropped.Add(1)
	}
	w.mu.Unlock()

	if !w.config.OnlySink {
		fmt.Fprintln(os.Stdout, line)
	}
	if !queued {
		if err := w.fallback.writeLine(line); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// Close stops accepting entries, drains the queue, and closes the Kafka writer.
func (w *KafkaWriter) Close() error {
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		if w.lines != nil {
			close(w.lines)
		}
		w.mu.Unlock()

		if w.done != nil {
			<-w.done
			w.closeErr = w.config.Writer.Close()
		}
	})
	return w.closeErr
}

func (w *KafkaWriter) run() {
	defer close(w.done)
	ticker := time.NewTicker(w.config.FlushInterval)
	defer ticker.Stop()

	var batch []kafka.Message
	flushBatch := func() {
		w.flush(batch)
		clear(batch)
		batch = batch[:0]
	}
	for {
		select {
		case line, ok := <-w.lines:
			if !ok {
				flushBatch()
				return
			}
			message, err := w.messageFor(line)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Kafka log writer (%s): failed to encode log: %v\n", w.config.ServiceName, err)
				_ = w.fallback.writeLine(line)
				continue
			}
			batch = append(batch, message)
			if int64(len(batch)) >= w.config.BatchSize {
				flushBatch()
			}
		case <-ticker.C:
			flushBatch()
		}
	}
}

func (w *KafkaWriter) flush(batch []kafka.Message) {
	if dropped := w.dropped.Swap(0); dropped > 0 {
		fmt.Fprintf(os.Stderr, "Kafka log writer (%s): queue full, skipped remote delivery for %d log entries\n", w.config.ServiceName, dropped)
	}
	if len(batch) == 0 {
		return
	}
	if err := w.config.Writer.WriteMessages(context.Background(), batch...); err != nil {
		w.fallbackBatch(batch, err)
	}
}

type kafkaFallbackLine string

func (w *KafkaWriter) fallbackBatch(batch []kafka.Message, err error) {
	fmt.Fprintf(os.Stderr, "Kafka log writer (%s): failed to send batch: %v\n", w.config.ServiceName, err)
	var writeErrors kafka.WriteErrors
	hasPerMessageErrors := errors.As(err, &writeErrors) && len(writeErrors) == len(batch)
	for i, message := range batch {
		if hasPerMessageErrors && writeErrors[i] == nil {
			continue
		}
		if line, ok := message.WriterData.(kafkaFallbackLine); ok {
			_ = w.fallback.writeLine(string(line))
		}
	}
}

func (w *KafkaWriter) messageFor(line string) (kafka.Message, error) {
	var payload map[string]any
	if err := json.Unmarshal([]byte(line), &payload); err != nil {
		return kafka.Message{}, err
	}

	level := payload["level"]
	statusCode := payload["status_code"]
	spanID := payload["span_id"]
	traceID := payload["trace_id"]

	job := w.config.ServiceName
	if w.config.ServiceNamespace != "" {
		job = fmt.Sprintf("%s/%s", w.config.ServiceNamespace, w.config.ServiceName)
	}

	headers := []kafka.Header{
		{Key: "job", Value: []byte(job)},
		{Key: "instance", Value: []byte(w.config.ServiceInstanceID)},
		{Key: "deployment_environment", Value: []byte(w.config.Env)},
		{Key: "version", Value: []byte(w.config.ServiceVersion)},
		{Key: "level", Value: fmt.Appendf(nil, "%v", level)},
		{Key: "service_namespace", Value: []byte(w.config.ServiceNamespace)},
		{Key: "service_name", Value: []byte(w.config.ServiceName)},
	}

	if statusCode != nil {
		headers = append(headers, kafka.Header{
			Key: "status_code", Value: fmt.Appendf(nil, "%v", statusCode),
		})
	}
	if spanID != nil {
		headers = append(headers, kafka.Header{
			Key: "span_id", Value: fmt.Appendf(nil, "%v", spanID),
		})
	}
	if traceID != nil {
		headers = append(headers, kafka.Header{
			Key: "trace_id", Value: fmt.Appendf(nil, "%v", traceID),
		})
	}

	value, err := json.Marshal(payload)
	if err != nil {
		return kafka.Message{}, err
	}
	return kafka.Message{
		Value:      value,
		Headers:    headers,
		WriterData: kafkaFallbackLine(line),
	}, nil
}
