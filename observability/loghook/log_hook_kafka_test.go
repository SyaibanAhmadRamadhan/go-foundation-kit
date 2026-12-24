package loghook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/protocol/metadata"
	"github.com/segmentio/kafka-go/protocol/produce"
)

func TestKafkaHookFallsBackWhenProduceFails(t *testing.T) {
	for _, async := range []bool{false, true} {
		t.Run("async="+strconv.FormatBool(async), func(t *testing.T) {
			var fallback bytes.Buffer
			hook, err := NewKafkaHook(KafkaHookConfig{
				Writer: &kafka.Writer{
					Addr:         kafka.TCP("unused:9092"),
					Topic:        "logs",
					Async:        async,
					BatchSize:    1,
					MaxAttempts:  1,
					RequiredAcks: kafka.RequireOne,
					Transport:    kafkaLogTestTransport{produceErr: errors.New("broker unavailable")},
				},
				OnlySink:       true,
				FallbackWriter: &fallback,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer hook.Close()
			line := `{"message": "preserve original JSON", "level":"warn"}` + "\n"
			if _, err := hook.Write([]byte(line)); err != nil {
				t.Fatal(err)
			}
			if err := hook.Close(); err != nil {
				t.Fatal(err)
			}
			if got := fallback.String(); got != line {
				t.Errorf("fallback = %q, want %q", got, line)
			}
		})
	}
}

func TestKafkaHookConfigDefaults(t *testing.T) {
	hook, err := NewKafkaHook(KafkaHookConfig{Writer: &kafka.Writer{}})
	if err != nil {
		t.Fatal(err)
	}
	defer hook.Close()

	if cap(hook.lines) != 1024 || hook.config.BatchSize != 10 || hook.config.FlushInterval != 3*time.Second {
		t.Errorf("unexpected defaults: queue=%d batch=%d interval=%v",
			cap(hook.lines), hook.config.BatchSize, hook.config.FlushInterval)
	}
}

func TestKafkaHookBatchesAndDrainsOnClose(t *testing.T) {
	const line = `{"level":"info","trace_id":"trace"}`
	const batchSize = 3
	var fallback bytes.Buffer
	delivered := make(chan []kafka.Message, batchSize+1)
	hook, err := NewKafkaHook(KafkaHookConfig{
		Writer: &kafka.Writer{
			Addr:         kafka.TCP("unused:9092"),
			Topic:        "logs",
			BatchSize:    batchSize,
			BatchTimeout: time.Millisecond,
			MaxAttempts:  1,
			RequiredAcks: kafka.RequireOne,
			Transport:    kafkaLogTestTransport{},
			Completion: func(messages []kafka.Message, err error) {
				if err != nil {
					t.Errorf("Kafka delivery: %v", err)
				}
				delivered <- messages
			},
		},
		ServiceNamespace: "test",
		ServiceName:      "service",
		ServiceVersion:   "1",
		OnlySink:         true,
		FallbackWriter:   &fallback,
		BatchSize:        batchSize,
		QueueCapacity:    batchSize + 1,
		FlushInterval:    time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hook.Close()

	for range batchSize + 1 {
		if n, err := hook.Write([]byte(line)); n != len(line) || err != nil {
			t.Fatalf("write returned (%d, %v)", n, err)
		}
	}

	select {
	case batch := <-delivered:
		if len(batch) != batchSize {
			t.Fatalf("first batch has %d entries, want %d", len(batch), batchSize)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("full batch was not sent before close")
	}

	if err := hook.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if len(delivered) != 1 {
		t.Fatalf("got %d batches on close, want 1", len(delivered))
	}
	batch := <-delivered
	if len(batch) != 1 || string(batch[0].Value) != line {
		t.Fatalf("unexpected final batch: %+v", batch)
	}
	headers := make(map[string]string)
	for _, header := range batch[0].Headers {
		headers[header.Key] = string(header.Value)
	}
	if headers["job"] != "test/service" || headers["version"] != "1" || headers["trace_id"] != "trace" {
		t.Errorf("unexpected Kafka headers: %v", headers)
	}
	if _, err := hook.Write([]byte(line)); err != nil {
		t.Fatalf("write after close: %v", err)
	}
	if got := fallback.String(); got != line+"\n" {
		t.Errorf("fallback after close = %q, want %q", got, line+"\n")
	}
}

type kafkaLogTestTransport struct{ produceErr error }

func (transport kafkaLogTestTransport) RoundTrip(_ context.Context, _ net.Addr, req kafka.Request) (kafka.Response, error) {
	switch req.(type) {
	case *metadata.Request:
		return &metadata.Response{Topics: []metadata.ResponseTopic{{
			Name:       "logs",
			Partitions: []metadata.ResponsePartition{{}},
		}}}, nil
	case *produce.Request:
		if transport.produceErr != nil {
			return nil, transport.produceErr
		}
		return &produce.Response{Topics: []produce.ResponseTopic{{
			Partitions: []produce.ResponsePartition{{}},
		}}}, nil
	default:
		return nil, fmt.Errorf("unexpected Kafka request: %T", req)
	}
}
