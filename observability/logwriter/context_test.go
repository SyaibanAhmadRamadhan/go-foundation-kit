package logwriter

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/segmentio/kafka-go"
)

func TestContextFieldsReachKafkaAndFile(t *testing.T) {
	originalLogger, originalTimeFormat := log.Logger, zerolog.TimeFieldFormat
	t.Cleanup(func() {
		log.Logger, zerolog.TimeFieldFormat = originalLogger, originalTimeFormat
	})
	ctx := observability.SetRequestID(t.Context(), "request-1")
	const message = "event with context"

	t.Run("kafka", func(t *testing.T) {
		var output bytes.Buffer
		writer, err := NewKafkaWriter(KafkaWriterConfig{
			Writer: &kafka.Writer{
				Addr:         kafka.TCP("unused:9092"),
				Topic:        "logs",
				BatchSize:    1,
				RequiredAcks: kafka.RequireOne,
				Transport:    kafkaLogTestTransport{},
				Completion: func(messages []kafka.Message, _ error) {
					for _, entry := range messages {
						output.Write(entry.Value)
						output.WriteByte('\n')
					}
				},
			},
			OnlySink: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		observability.NewLog(observability.LogConfig{Writer: writer})
		log.Info().Ctx(ctx).Msg(message)
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		assertRequestIDInLog(t, output.Bytes(), message)
	})

	t.Run("file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "application.log")
		writer := NewRotatingWriter(path, 1, 1, 1, false, "", "", "", "", "")
		observability.NewLog(observability.LogConfig{Writer: writer})
		log.Info().Ctx(ctx).Msg(message)
		writer.Close()

		output, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		assertRequestIDInLog(t, output, message)
	})
}

func assertRequestIDInLog(t *testing.T, output []byte, message string) {
	t.Helper()
	for _, line := range bytes.Split(output, []byte{'\n'}) {
		if !bytes.Contains(line, []byte(`"message":"`+message+`"`)) {
			continue
		}
		if bytes.Count(line, []byte(`"request_id":"request-1"`)) != 1 {
			t.Errorf("expected request ID once in log: %s", line)
		}
		return
	}
	t.Errorf("event %q not found in logs: %s", message, output)
}
