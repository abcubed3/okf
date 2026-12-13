package mcp

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/abcubed3/okf/pkg/telemetry"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func newInstrumentedTestServer(t *testing.T) (*Server, *tracetest.SpanRecorder, *sdkmetric.ManualReader) {
	t.Helper()
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		_ = mp.Shutdown(context.Background())
	})

	srv, err := NewMCPServerWithOptions("../../../testdata/bundles/sample", Options{
		TracerProvider: tp,
		MeterProvider:  mp,
		Propagator:     telemetry.NewPropagator(),
	})
	if err != nil {
		t.Fatalf("NewMCPServerWithOptions failed: %v", err)
	}
	return srv, sr, reader
}

func spanAttrMap(s sdktrace.ReadOnlySpan) map[string]string {
	m := make(map[string]string, len(s.Attributes()))
	for _, kv := range s.Attributes() {
		m[string(kv.Key)] = kv.Value.Emit()
	}
	return m
}

func findSpanByName(spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	for _, s := range spans {
		if s.Name() == name {
			return s
		}
	}
	return nil
}

func collectDurationHistogram(t *testing.T, reader *sdkmetric.ManualReader) metricdata.Histogram[float64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("ManualReader.Collect failed: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == metricServerOperationDuration {
				if m.Unit != "s" {
					t.Errorf("metric unit = %q, want %q", m.Unit, "s")
				}
				h, ok := m.Data.(metricdata.Histogram[float64])
				if !ok {
					t.Fatalf("expected Float64 Histogram data, got %T", m.Data)
				}
				return h
			}
		}
	}
	t.Fatalf("metric %q not found in collected metrics", metricServerOperationDuration)
	return metricdata.Histogram[float64]{}
}

func hasMetricPoint(hist metricdata.Histogram[float64], wantAttrs map[string]string) bool {
	for _, dp := range hist.DataPoints {
		if dp.Count == 0 {
			continue
		}
		matched := true
		for k, wantV := range wantAttrs {
			val, ok := dp.Attributes.Value(attribute.Key(k))
			if !ok || val.Emit() != wantV {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func TestOTelMiddleware_SpansMetricsAndErrors(t *testing.T) {
	srv, sr, reader := newInstrumentedTestServer(t)

	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = srv.sdkServer.Run(withNetworkTransport(ctx, "pipe"), serverTransport)
	}()

	client := sdk.NewClient(&sdk.Implementation{Name: "otel-test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect failed: %v", err)
	}
	defer func() { _ = session.Close() }()

	// 1. Successful tool call
	if _, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "list_concepts"}); err != nil {
		t.Fatalf("CallTool list_concepts failed: %v", err)
	}

	// 2. Tool-level error (IsError=true)
	toolErrRes, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name:      "get_concept",
		Arguments: map[string]any{"id": "nonexistent/concept"},
	})
	if err != nil {
		t.Fatalf("CallTool get_concept unexpected protocol error: %v", err)
	}
	if !toolErrRes.IsError {
		t.Fatalf("expected get_concept on nonexistent ID to return IsError=true")
	}

	// 3. Successful resource read
	if _, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: "okf://index"}); err != nil {
		t.Fatalf("ReadResource okf://index failed: %v", err)
	}

	// 4. Failing resource read
	if _, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: "okf://concept/does-not-exist"}); err == nil {
		t.Fatalf("expected ReadResource on missing concept to fail")
	}

	// 5. Prompt fetch
	if _, err := session.GetPrompt(ctx, &sdk.GetPromptParams{
		Name:      "okf_concept_context",
		Arguments: map[string]string{"id": "tables/users", "depth": "1"},
	}); err != nil {
		t.Fatalf("GetPrompt failed: %v", err)
	}

	spans := sr.Ended()

	// Verify session lifecycle span (go-sdk v1.8.0 uses server/discover or initialize)
	initSpan := findSpanByName(spans, "initialize")
	if initSpan == nil {
		initSpan = findSpanByName(spans, "server/discover")
	}
	if initSpan == nil {
		names := make([]string, len(spans))
		for i, s := range spans {
			names[i] = s.Name()
		}
		t.Fatalf("expected session lifecycle span ('initialize' or 'server/discover'); got spans: %v", names)
	}
	if initSpan.SpanKind() != trace.SpanKindServer {
		t.Errorf("lifecycle span kind = %v, want SpanKindServer", initSpan.SpanKind())
	}
	initAttrs := spanAttrMap(initSpan)
	if initAttrs[attrMCPMethodName] != initSpan.Name() {
		t.Errorf("lifecycle mcp.method.name = %q, want %q", initAttrs[attrMCPMethodName], initSpan.Name())
	}
	if initAttrs[attrNetworkTransport] != "pipe" {
		t.Errorf("lifecycle network.transport = %q, want pipe", initAttrs[attrNetworkTransport])
	}

	// Verify tools/call list_concepts span
	listSpan := findSpanByName(spans, "tools/call list_concepts")
	if listSpan == nil {
		t.Fatalf("expected 'tools/call list_concepts' span")
	}
	listAttrs := spanAttrMap(listSpan)
	if listAttrs[attrMCPMethodName] != "tools/call" {
		t.Errorf("mcp.method.name = %q, want tools/call", listAttrs[attrMCPMethodName])
	}
	if listAttrs[attrGenAIOperationName] != "execute_tool" {
		t.Errorf("gen_ai.operation.name = %q, want execute_tool", listAttrs[attrGenAIOperationName])
	}
	if listAttrs[attrGenAIToolName] != "list_concepts" {
		t.Errorf("gen_ai.tool.name = %q, want list_concepts", listAttrs[attrGenAIToolName])
	}
	if listSpan.Status().Code == codes.Error {
		t.Errorf("expected non-error status on successful tool call")
	}

	// Verify tool error span
	errToolSpan := findSpanByName(spans, "tools/call get_concept")
	if errToolSpan == nil {
		t.Fatalf("expected 'tools/call get_concept' span")
	}
	if errToolSpan.Status().Code != codes.Error {
		t.Errorf("expected codes.Error on failing tool call, got %v", errToolSpan.Status().Code)
	}
	if spanAttrMap(errToolSpan)[attrErrorType] != "tool_error" {
		t.Errorf("error.type = %q, want tool_error", spanAttrMap(errToolSpan)[attrErrorType])
	}

	// Verify resources/read success span
	resSpan := findSpanByName(spans, "resources/read okf://index")
	if resSpan == nil {
		t.Fatalf("expected 'resources/read okf://index' span")
	}
	resAttrs := spanAttrMap(resSpan)
	if resAttrs[attrMCPMethodName] != "resources/read" || resAttrs[attrMCPResourceURI] != "okf://index" {
		t.Errorf("unexpected resources/read attrs: %v", resAttrs)
	}

	// Verify resources/read error span
	errResSpan := findSpanByName(spans, "resources/read okf://concept/does-not-exist")
	if errResSpan == nil {
		t.Fatalf("expected 'resources/read okf://concept/does-not-exist' span")
	}
	if errResSpan.Status().Code != codes.Error {
		t.Errorf("expected codes.Error on failing resource read, got %v", errResSpan.Status().Code)
	}
	if spanAttrMap(errResSpan)[attrErrorType] == "" {
		t.Errorf("expected error.type attribute on failing resource read")
	}
	if len(errResSpan.Events()) == 0 {
		t.Errorf("expected error event recorded on failing resource read span")
	}

	// Verify prompts/get span
	promptSpan := findSpanByName(spans, "prompts/get okf_concept_context")
	if promptSpan == nil {
		t.Fatalf("expected 'prompts/get okf_concept_context' span")
	}
	promptAttrs := spanAttrMap(promptSpan)
	if promptAttrs[attrMCPMethodName] != "prompts/get" || promptAttrs[attrGenAIPromptName] != "okf_concept_context" {
		t.Errorf("unexpected prompts/get attrs: %v", promptAttrs)
	}

	// Verify duration histogram metrics
	hist := collectDurationHistogram(t, reader)
	if !hasMetricPoint(hist, map[string]string{
		attrMCPMethodName:      "tools/call",
		attrGenAIOperationName: "execute_tool",
		attrGenAIToolName:      "list_concepts",
		attrNetworkTransport:   "pipe",
	}) {
		t.Errorf("missing duration metric point for tools/call list_concepts")
	}
	if !hasMetricPoint(hist, map[string]string{
		attrMCPMethodName:      "tools/call",
		attrGenAIOperationName: "execute_tool",
		attrGenAIToolName:      "get_concept",
		attrErrorType:          "tool_error",
	}) {
		t.Errorf("missing duration metric point for failing tools/call get_concept")
	}
	if !hasMetricPoint(hist, map[string]string{
		attrMCPMethodName: "resources/read",
	}) {
		t.Errorf("missing duration metric point for resources/read")
	}
	if !hasMetricPoint(hist, map[string]string{
		attrMCPMethodName:   "prompts/get",
		attrGenAIPromptName: "okf_concept_context",
	}) {
		t.Errorf("missing duration metric point for prompts/get")
	}
	// Ensure high-cardinality session ID is never placed on metrics.
	for _, dp := range hist.DataPoints {
		if _, has := dp.Attributes.Value(attribute.Key(attrMCPSessionID)); has {
			t.Errorf("unexpected high-cardinality %s attribute on metric data point", attrMCPSessionID)
		}
	}
}

func TestOTelMiddleware_StdioMetaContextAndBaggagePropagation(t *testing.T) {
	srv, sr, _ := newInstrumentedTestServer(t)

	// Capture baggage inside a middleware downstream of OTel middleware.
	var (
		mu              sync.Mutex
		capturedBaggage string
	)
	srv.sdkServer.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "tools/call" {
				mu.Lock()
				capturedBaggage = baggage.FromContext(ctx).Member("tenant").Value()
				mu.Unlock()
			}
			return next(ctx, method, req)
		}
	})
	// Re-order note: AddReceivingMiddleware wraps existing handler from outside in,
	// so instead verify baggage via a custom tool handler registered on the server.
	sdk.AddTool(srv.sdkServer, &sdk.Tool{
		Name:        "check_baggage",
		Description: "test helper tool",
	}, func(ctx context.Context, req *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, struct{}, error) {
		mu.Lock()
		capturedBaggage = baggage.FromContext(ctx).Member("tenant").Value()
		mu.Unlock()
		return &sdk.CallToolResult{
			Content: []sdk.Content{&sdk.TextContent{Text: "ok"}},
		}, struct{}{}, nil
	})

	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _ = srv.sdkServer.Run(withNetworkTransport(ctx, "pipe"), serverTransport) }()

	client := sdk.NewClient(&sdk.Implementation{Name: "meta-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect failed: %v", err)
	}
	defer func() { _ = session.Close() }()

	const (
		wantTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
		wantSpanID  = "00f067aa0ba902b7"
	)
	_, err = session.CallTool(ctx, &sdk.CallToolParams{
		Name: "check_baggage",
		Meta: sdk.Meta{
			"traceparent": "00-" + wantTraceID + "-" + wantSpanID + "-01",
			"tracestate":  "vendor=okf",
			"baggage":     "tenant=acme",
		},
	})
	if err != nil {
		t.Fatalf("CallTool check_baggage failed: %v", err)
	}

	span := findSpanByName(sr.Ended(), "tools/call check_baggage")
	if span == nil {
		t.Fatalf("expected 'tools/call check_baggage' span")
	}
	if !span.Parent().IsValid() {
		t.Fatalf("expected valid parent SpanContext extracted from _meta")
	}
	if span.Parent().TraceID().String() != wantTraceID {
		t.Errorf("parent TraceID = %s, want %s", span.Parent().TraceID().String(), wantTraceID)
	}
	if span.Parent().SpanID().String() != wantSpanID {
		t.Errorf("parent SpanID = %s, want %s", span.Parent().SpanID().String(), wantSpanID)
	}
	if span.Parent().TraceState().Get("vendor") != "okf" {
		t.Errorf("parent TraceState vendor = %q, want okf", span.Parent().TraceState().Get("vendor"))
	}

	mu.Lock()
	gotBag := capturedBaggage
	mu.Unlock()
	if gotBag != "acme" {
		t.Errorf("baggage tenant in tool handler = %q, want acme", gotBag)
	}
}

func TestHTTPHandler_CORSAllowsOTelHeadersAndExtractsParentContext(t *testing.T) {
	srv, sr, reader := newInstrumentedTestServer(t)
	srv.Token = "secret-bearer-token"
	handler := srv.httpHandler(true)

	// 1. Verify CORS preflight allows traceparent, tracestate, and baggage
	t.Run("cors_preflight_allows_w3c_headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:8080/", nil)
		req.Host = "127.0.0.1:8080"
		req.Header.Set("Origin", "http://localhost:3000")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("OPTIONS status = %d, want 200", rec.Code)
		}
		allowHeaders := strings.ToLower(rec.Header().Get("Access-Control-Allow-Headers"))
		for _, hdr := range []string{"traceparent", "tracestate", "baggage"} {
			if !strings.Contains(allowHeaders, hdr) {
				t.Errorf("Access-Control-Allow-Headers = %q, missing %q", allowHeaders, hdr)
			}
		}
	})

	// 2. Verify incoming HTTP traceparent/tracestate/baggage link parent context on server spans
	t.Run("http_extracts_tracecontext_and_never_records_bearer_token", func(t *testing.T) {
		const (
			wantTraceID = "0af7651916cd43dd8448eb211c80319c"
			wantSpanID  = "b7ad6b7169203331"
		)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/", bytes.NewBufferString(testInitializeBody))
		req.Host = "127.0.0.1:8080"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer secret-bearer-token")
		req.Header.Set("traceparent", "00-"+wantTraceID+"-"+wantSpanID+"-01")
		req.Header.Set("tracestate", "congo=t61rcWkgMzE")
		req.Header.Set("baggage", "env=staging")

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST initialize status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}

		initSpan := findSpanByName(sr.Ended(), "initialize")
		if initSpan == nil {
			t.Fatalf("expected 'initialize' span for HTTP request")
		}
		if !initSpan.Parent().IsValid() {
			t.Fatalf("expected valid parent SpanContext from HTTP traceparent header")
		}
		if initSpan.Parent().TraceID().String() != wantTraceID {
			t.Errorf("parent TraceID = %s, want %s", initSpan.Parent().TraceID().String(), wantTraceID)
		}
		if initSpan.Parent().SpanID().String() != wantSpanID {
			t.Errorf("parent SpanID = %s, want %s", initSpan.Parent().SpanID().String(), wantSpanID)
		}
		if initSpan.Parent().TraceState().Get("congo") != "t61rcWkgMzE" {
			t.Errorf("parent TraceState congo = %q, want t61rcWkgMzE", initSpan.Parent().TraceState().Get("congo"))
		}

		attrs := spanAttrMap(initSpan)
		if attrs[attrNetworkTransport] != "tcp" {
			t.Errorf("network.transport = %q, want tcp", attrs[attrNetworkTransport])
		}
		if attrs[attrMCPSessionID] == "" {
			t.Errorf("expected mcp.session.id on HTTP initialize span")
		}
		// Security guardrail: ensure bearer token is never present in any span attribute.
		for k, v := range attrs {
			if strings.Contains(v, "secret-bearer-token") {
				t.Errorf("security violation: bearer token leaked into span attribute %s", k)
			}
		}

		hist := collectDurationHistogram(t, reader)
		if !hasMetricPoint(hist, map[string]string{
			attrMCPMethodName:    "initialize",
			attrNetworkTransport: "tcp",
		}) {
			t.Errorf("missing duration metric point for HTTP initialize")
		}
	})
}

func BenchmarkMCPToolsCall_NoopOTel(b *testing.B) {
	srv, err := NewMCPServer("../../../testdata/bundles/sample")
	if err != nil {
		b.Fatalf("NewMCPServer failed: %v", err)
	}

	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _ = srv.sdkServer.Run(ctx, serverTransport) }()

	client := sdk.NewClient(&sdk.Implementation{Name: "bench-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		b.Fatalf("client.Connect failed: %v", err)
	}
	defer func() { _ = session.Close() }()

	params := &sdk.CallToolParams{Name: "list_concepts"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := session.CallTool(ctx, params); err != nil {
			b.Fatalf("CallTool failed: %v", err)
		}
	}
}
