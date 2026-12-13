package telemetry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func clearOTelEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"OTEL_SDK_DISABLED",
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_PROTOCOL",
		"OTEL_SERVICE_NAME",
		"OTEL_TRACES_EXPORTER",
		"OTEL_METRICS_EXPORTER",
	} {
		t.Setenv(k, "")
	}
}

func TestInitOTel_DefaultNoop(t *testing.T) {
	clearOTelEnv(t)

	p, err := InitOTel(context.Background(), OTelConfig{})
	if err != nil {
		t.Fatalf("InitOTel returned unexpected error: %v", err)
	}
	if p.Enabled {
		t.Errorf("expected Enabled=false by default")
	}
	if p.TracerProvider == nil || p.MeterProvider == nil || p.Propagator == nil {
		t.Fatalf("expected non-nil providers and propagator")
	}

	// Verify no-op span is not recording.
	_, span := p.TracerProvider.Tracer("test").Start(context.Background(), "op")
	if span.IsRecording() {
		t.Errorf("expected no-op span to not be recording")
	}
	span.End()

	if err := p.Shutdown(context.Background()); err != nil {
		t.Errorf("no-op Shutdown returned error: %v", err)
	}
}

func TestInitOTel_SDKDisabledOverridesEndpoint(t *testing.T) {
	clearOTelEnv(t)
	t.Setenv("OTEL_SDK_DISABLED", "true")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")

	p, err := InitOTel(context.Background(), OTelConfig{
		Enabled:  true,
		Endpoint: "http://127.0.0.1:4318",
	})
	if err != nil {
		t.Fatalf("InitOTel returned unexpected error: %v", err)
	}
	if p.Enabled {
		t.Errorf("expected Enabled=false when OTEL_SDK_DISABLED=true")
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown returned error: %v", err)
	}
}

func TestInitOTel_UnsupportedProtocol(t *testing.T) {
	clearOTelEnv(t)

	_, err := InitOTel(context.Background(), OTelConfig{
		Endpoint: "http://127.0.0.1:4318",
		Protocol: "invalid-proto",
	})
	if err == nil {
		t.Fatalf("expected error for unsupported protocol, got nil")
	}
}

func TestInitOTel_OTLPHTTPExportAndGracefulShutdown(t *testing.T) {
	clearOTelEnv(t)

	var traceReqs, metricReqs atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		switch r.URL.Path {
		case "/v1/traces":
			traceReqs.Add(1)
		case "/v1/metrics":
			metricReqs.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	ctx := context.Background()
	p, err := InitOTel(ctx, OTelConfig{
		Endpoint:       collector.URL,
		ServiceName:    "okf-test-service",
		ServiceVersion: "1.2.3",
	})
	if err != nil {
		t.Fatalf("InitOTel failed: %v", err)
	}
	if !p.Enabled {
		t.Fatalf("expected Enabled=true when Endpoint is set")
	}

	// Emit a span and a metric.
	_, span := p.TracerProvider.Tracer("test").Start(ctx, "tools/call list_concepts")
	if !span.IsRecording() {
		t.Errorf("expected recording span when OTel is enabled")
	}
	span.End()

	hist, err := p.MeterProvider.Meter("test").Float64Histogram("mcp.server.operation.duration")
	if err != nil {
		t.Fatalf("failed to create histogram: %v", err)
	}
	hist.Record(ctx, 0.042)

	shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := p.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	if traceReqs.Load() == 0 {
		t.Errorf("expected at least 1 OTLP trace export request on shutdown, got 0")
	}
	if metricReqs.Load() == 0 {
		t.Errorf("expected at least 1 OTLP metric export request on shutdown, got 0")
	}
}

func TestInitOTel_EnvVarEndpointEnablesExport(t *testing.T) {
	clearOTelEnv(t)

	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)
	t.Setenv("OTEL_SERVICE_NAME", "okf-env-service")

	p, err := InitOTel(context.Background(), OTelConfig{})
	if err != nil {
		t.Fatalf("InitOTel failed: %v", err)
	}
	if !p.Enabled {
		t.Fatalf("expected Enabled=true when OTEL_EXPORTER_OTLP_ENDPOINT is set")
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestNewPropagator_TraceContextAndBaggage(t *testing.T) {
	prop := NewPropagator()
	inCarrier := propagation.MapCarrier{
		"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"tracestate":  "rojo=00f067aa0ba902b7",
		"baggage":     "tenant=acme,env=prod",
	}

	ctx := prop.Extract(context.Background(), inCarrier)
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		t.Fatalf("expected valid SpanContext after extraction")
	}
	if sc.TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("TraceID = %s, want 4bf92f3577b34da6a3ce929d0e0e4736", sc.TraceID().String())
	}
	if sc.TraceState().Get("rojo") != "00f067aa0ba902b7" {
		t.Errorf("TraceState rojo = %q, want 00f067aa0ba902b7", sc.TraceState().Get("rojo"))
	}
	bag := baggage.FromContext(ctx)
	if bag.Member("tenant").Value() != "acme" || bag.Member("env").Value() != "prod" {
		t.Errorf("unexpected baggage: %s", bag.String())
	}

	outCarrier := propagation.MapCarrier{}
	prop.Inject(ctx, outCarrier)
	if outCarrier["traceparent"] != inCarrier["traceparent"] {
		t.Errorf("injected traceparent = %q, want %q", outCarrier["traceparent"], inCarrier["traceparent"])
	}
	if outCarrier["tracestate"] != inCarrier["tracestate"] {
		t.Errorf("injected tracestate = %q, want %q", outCarrier["tracestate"], inCarrier["tracestate"])
	}
	if outCarrier["baggage"] == "" {
		t.Errorf("expected injected baggage header")
	}
}

func TestInitOTel_IsolatedFromAnonymousCLIEvent(t *testing.T) {
	clearOTelEnv(t)
	// Disabling OKF anonymous CLI telemetry must NOT disable OTel.
	t.Setenv("OKF_TELEMETRY_DISABLED", "1")
	t.Setenv("DO_NOT_TRACK", "1")

	if !IsDisabled() {
		t.Fatalf("expected IsDisabled()=true when OKF_TELEMETRY_DISABLED=1")
	}

	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	p, err := InitOTel(context.Background(), OTelConfig{Endpoint: collector.URL})
	if err != nil {
		t.Fatalf("InitOTel failed: %v", err)
	}
	if !p.Enabled {
		t.Errorf("expected OTel to remain enabled independently of OKF_TELEMETRY_DISABLED/DO_NOT_TRACK")
	}
	_ = p.Shutdown(context.Background())

	// Calling SendEvent when OKF_TELEMETRY_DISABLED=1 is a safe no-op and does not touch OTel.
	SendEvent("test_event", "test_bundle")

	// Conversely, OTEL_SDK_DISABLED=true must NOT change IsDisabled() for anonymous CLI events.
	t.Setenv("OKF_TELEMETRY_DISABLED", "")
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("OTEL_SDK_DISABLED", "true")
	if IsDisabled() {
		t.Errorf("expected IsDisabled()=false when only OTEL_SDK_DISABLED=true is set")
	}
}
