package observability

import (
	"context"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability/otelx"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/sdk/metric"
)

// OptionParams defines the configuration for setting up OpenTelemetry observability.
type OptionParams struct {
	ServiceName  string // The name of the service used for tracing.
	Env          string // The environment (e.g., "development", "staging", "production").
	OtlpEndpoint string // The OTLP exporter endpoint.
	OtlpUsername string // The username for OTLP authentication.
	OtlpPassword string // The password for OTLP authentication.
}

// NewObservabilityOtel initializes OpenTelemetry tracing and returns a tracer and cleanup function.
//
// It returns:
//   - trace.Tracer: the tracer instance to be used for creating spans.
//   - func(): a cleanup function that should be called before shutdown.
//   - error: if initialization fails.
func NewObservabilityOtel(params OptionParams) (func(), error) {
	closeFuncTrace, err := otelx.NewTrace().
		WithGlobalTraceProvider().
		WithExporterGrpcBasicAuth(
			context.Background(),
			params.OtlpUsername,
			params.OtlpPassword,
			params.OtlpEndpoint,
			otlptracegrpc.WithInsecure(),
		).
		Init(context.Background(), params.ServiceName)
	if err != nil {
		return nil, err
	}

	closeFuncMetric, err := otelx.NewMetric().
		WithGlobalMetricProvider().
		WithExporterGrpcBasicAuth(
			context.Background(),
			params.OtlpUsername,
			params.OtlpPassword,
			params.OtlpEndpoint,
			otlpmetricgrpc.WithInsecure(),
		).
		WithPeriodicReader(
			metric.WithInterval(3*time.Second),
		).
		Init(context.Background(), params.ServiceName)

	return func() {
		closeFuncTrace()
		closeFuncMetric()
	}, err
}
