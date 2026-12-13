package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
)

const defaultOTelServiceName = "okf-mcp-server"

// OTelConfig configures OpenTelemetry tracing, metrics, and context propagation.
type OTelConfig struct {
	// Enabled explicitly enables OTLP export even when Endpoint is empty
	// (relying on standard OTEL_EXPORTER_OTLP_* environment variables or SDK defaults).
	Enabled bool
	// Endpoint overrides OTEL_EXPORTER_OTLP_ENDPOINT when non-empty.
	// Accepts either a full URL (e.g. "http://localhost:4318") or host:port.
	Endpoint string
	// Protocol overrides OTEL_EXPORTER_OTLP_PROTOCOL when non-empty.
	// Supported values: "http/protobuf" (default) and "grpc".
	Protocol string
	// Insecure disables TLS when connecting to a host:port Endpoint.
	Insecure bool
	// ServiceName overrides OTEL_SERVICE_NAME when non-empty (defaults to "okf-mcp-server").
	ServiceName string
	// ServiceVersion sets the service.version resource attribute when non-empty.
	ServiceVersion string
}

// OTelProviders holds the configured OpenTelemetry providers, propagator, and shutdown hook.
type OTelProviders struct {
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
	Propagator     propagation.TextMapPropagator
	Enabled        bool

	shutdown func(context.Context) error
}

// Shutdown flushes and shuts down any active OpenTelemetry SDK providers.
// It is safe to call on nil or disabled providers.
func (p *OTelProviders) Shutdown(ctx context.Context) error {
	if p == nil || p.shutdown == nil {
		return nil
	}
	return p.shutdown(ctx)
}

// NewPropagator returns the composite W3C TraceContext and Baggage propagator.
func NewPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
}

// NewNoopProviders returns no-op OpenTelemetry providers with the composite W3C propagator.
func NewNoopProviders() *OTelProviders {
	return &OTelProviders{
		TracerProvider: nooptrace.NewTracerProvider(),
		MeterProvider:  noopmetric.NewMeterProvider(),
		Propagator:     NewPropagator(),
		Enabled:        false,
	}
}

// InitOTel initializes OpenTelemetry trace and metric providers with OTLP push export.
//
// OpenTelemetry is strictly opt-in: when OTEL_SDK_DISABLED=true, or when neither
// cfg.Enabled, cfg.Endpoint, nor any OTEL_EXPORTER_OTLP*_ENDPOINT environment
// variable is configured, InitOTel returns no-op providers with zero background
// goroutines and zero network traffic.
func InitOTel(ctx context.Context, cfg OTelConfig) (*OTelProviders, error) {
	if isOTelSDKDisabled() {
		return NewNoopProviders(), nil
	}

	endpoint := strings.TrimSpace(cfg.Endpoint)
	if !cfg.Enabled && endpoint == "" && !hasOTLPEndpointEnv() {
		return NewNoopProviders(), nil
	}

	protocol := resolveOTelProtocol(cfg.Protocol)
	if protocol != "http/protobuf" && protocol != "grpc" {
		return nil, fmt.Errorf("unsupported OTLP protocol %q: expected \"http/protobuf\" or \"grpc\"", protocol)
	}

	res, err := buildOTelResource(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("build OpenTelemetry resource: %w", err)
	}

	var (
		tp          trace.TracerProvider = nooptrace.NewTracerProvider()
		mp          metric.MeterProvider = noopmetric.NewMeterProvider()
		shutdownFns []func(context.Context) error
	)

	tracesDisabled := strings.EqualFold(strings.TrimSpace(os.Getenv("OTEL_TRACES_EXPORTER")), "none")
	metricsDisabled := strings.EqualFold(strings.TrimSpace(os.Getenv("OTEL_METRICS_EXPORTER")), "none")

	if !tracesDisabled {
		traceExp, err := newOTLPTraceExporter(ctx, protocol, endpoint, cfg.Insecure)
		if err != nil {
			return nil, fmt.Errorf("create OTLP trace exporter: %w", err)
		}
		sdkTP := sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(traceExp),
			sdktrace.WithResource(res),
		)
		tp = sdkTP
		shutdownFns = append(shutdownFns, sdkTP.Shutdown)
	}

	if !metricsDisabled {
		metricExp, err := newOTLPMetricExporter(ctx, protocol, endpoint, cfg.Insecure)
		if err != nil {
			// Clean up trace provider if already created.
			for _, fn := range shutdownFns {
				_ = fn(ctx)
			}
			return nil, fmt.Errorf("create OTLP metric exporter: %w", err)
		}
		sdkMP := sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExp)),
			sdkmetric.WithResource(res),
		)
		mp = sdkMP
		shutdownFns = append(shutdownFns, sdkMP.Shutdown)
	}

	return &OTelProviders{
		TracerProvider: tp,
		MeterProvider:  mp,
		Propagator:     NewPropagator(),
		Enabled:        len(shutdownFns) > 0,
		shutdown: func(shutdownCtx context.Context) error {
			var errs []error
			for _, fn := range shutdownFns {
				if err := fn(shutdownCtx); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		},
	}, nil
}

func isOTelSDKDisabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED")), "true")
}

func hasOTLPEndpointEnv() bool {
	return strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) != "" ||
		strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")) != "" ||
		strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT")) != ""
}

func resolveOTelProtocol(flagProtocol string) string {
	p := strings.TrimSpace(flagProtocol)
	if p == "" {
		p = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"))
	}
	if p == "" {
		return "http/protobuf"
	}
	p = strings.ToLower(p)
	if p == "http" {
		return "http/protobuf"
	}
	return p
}

func buildOTelResource(ctx context.Context, cfg OTelConfig) (*resource.Resource, error) {
	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME"))
	}
	if serviceName == "" {
		serviceName = defaultOTelServiceName
	}

	attrs := []attribute.KeyValue{
		attribute.String("service.name", serviceName),
	}
	if v := strings.TrimSpace(cfg.ServiceVersion); v != "" {
		attrs = append(attrs, attribute.String("service.version", v))
	}

	return resource.New(
		ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithAttributes(attrs...),
	)
}

func hasURLScheme(endpoint string) bool {
	lower := strings.ToLower(endpoint)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func newOTLPTraceExporter(ctx context.Context, protocol, endpoint string, insecure bool) (sdktrace.SpanExporter, error) {
	if protocol == "grpc" {
		var opts []otlptracegrpc.Option
		if endpoint != "" {
			if hasURLScheme(endpoint) {
				opts = append(opts, otlptracegrpc.WithEndpointURL(endpoint))
			} else {
				opts = append(opts, otlptracegrpc.WithEndpoint(endpoint))
			}
		}
		if insecure {
			opts = append(opts, otlptracegrpc.WithInsecure())
		}
		return otlptracegrpc.New(ctx, opts...)
	}

	var opts []otlptracehttp.Option
	if endpoint != "" {
		if hasURLScheme(endpoint) {
			opts = append(opts, otlptracehttp.WithEndpointURL(endpoint))
		} else {
			opts = append(opts, otlptracehttp.WithEndpoint(endpoint))
		}
	}
	if insecure {
		opts = append(opts, otlptracehttp.WithInsecure())
	}
	return otlptracehttp.New(ctx, opts...)
}

func newOTLPMetricExporter(ctx context.Context, protocol, endpoint string, insecure bool) (sdkmetric.Exporter, error) {
	if protocol == "grpc" {
		var opts []otlpmetricgrpc.Option
		if endpoint != "" {
			if hasURLScheme(endpoint) {
				opts = append(opts, otlpmetricgrpc.WithEndpointURL(endpoint))
			} else {
				opts = append(opts, otlpmetricgrpc.WithEndpoint(endpoint))
			}
		}
		if insecure {
			opts = append(opts, otlpmetricgrpc.WithInsecure())
		}
		return otlpmetricgrpc.New(ctx, opts...)
	}

	var opts []otlpmetrichttp.Option
	if endpoint != "" {
		if hasURLScheme(endpoint) {
			opts = append(opts, otlpmetrichttp.WithEndpointURL(endpoint))
		} else {
			opts = append(opts, otlpmetrichttp.WithEndpoint(endpoint))
		}
	}
	if insecure {
		opts = append(opts, otlpmetrichttp.WithInsecure())
	}
	return otlpmetrichttp.New(ctx, opts...)
}
