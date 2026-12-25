package logcontext

import (
	"context"

	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel/trace"
)

type requestIDKey struct{}

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// Hook enriches events with trace, span, and request IDs before serialization.
type Hook struct{}

func (Hook) Run(event *zerolog.Event, _ zerolog.Level, _ string) {
	ctx := event.GetCtx()
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		event.Str("trace_id", span.TraceID().String()).Str("span_id", span.SpanID().String())
	}
	if requestID, _ := ctx.Value(requestIDKey{}).(string); requestID != "" {
		event.Str("request_id", requestID)
	}
}
