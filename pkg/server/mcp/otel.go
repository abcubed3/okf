package mcp

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/abcubed3/okf/pkg/telemetry"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
)

const (
	otelScopeName    = "github.com/abcubed3/okf/pkg/server/mcp"
	otelScopeVersion = "1.0.0"

	// OpenTelemetry GenAI MCP semantic convention attribute keys.
	attrMCPMethodName      = "mcp.method.name"
	attrMCPSessionID       = "mcp.session.id"
	attrMCPProtocolVersion = "mcp.protocol.version"
	attrMCPResourceURI     = "mcp.resource.uri"
	attrGenAIOperationName = "gen_ai.operation.name"
	attrGenAIToolName      = "gen_ai.tool.name"
	attrGenAIPromptName    = "gen_ai.prompt.name"
	attrNetworkTransport   = "network.transport"
	attrErrorType          = "error.type"

	// OpenTelemetry GenAI MCP semantic convention metric name.
	metricServerOperationDuration = "mcp.server.operation.duration"
)

// mcpDurationBuckets matches the OpenTelemetry GenAI MCP semantic convention
// explicit histogram bucket boundaries (in seconds).
var mcpDurationBuckets = []float64{
	0.01, 0.02, 0.05, 0.1, 0.2, 0.5, 1, 2, 5, 10, 30, 60, 120, 300,
}

// Options configures optional capabilities for NewMCPServerWithOptions.
type Options struct {
	// TracerProvider supplies the OpenTelemetry tracer provider.
	// Defaults to a no-op provider when nil.
	TracerProvider trace.TracerProvider
	// MeterProvider supplies the OpenTelemetry meter provider.
	// Defaults to a no-op provider when nil.
	MeterProvider metric.MeterProvider
	// Propagator extracts W3C TraceContext and Baggage from HTTP headers and JSON-RPC _meta.
	// Defaults to the composite W3C TraceContext + Baggage propagator when nil.
	Propagator propagation.TextMapPropagator
}

type transportCtxKey struct{}

func withNetworkTransport(ctx context.Context, transport string) context.Context {
	return context.WithValue(ctx, transportCtxKey{}, transport)
}

func networkTransportFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(transportCtxKey{}).(string); ok {
		return v
	}
	return ""
}

// metaCarrier adapts JSON-RPC params._meta (map[string]any) to propagation.TextMapCarrier.
type metaCarrier map[string]any

func (c metaCarrier) Get(key string) string {
	if v, ok := c[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	for k, v := range c {
		if strings.EqualFold(k, key) {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}

func (c metaCarrier) Set(key, value string) {
	c[key] = value
}

func (c metaCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for k, v := range c {
		if _, ok := v.(string); ok {
			keys = append(keys, k)
		}
	}
	return keys
}

func extractMetaContext(ctx context.Context, prop propagation.TextMapPropagator, meta map[string]any) context.Context {
	if prop == nil || len(meta) == 0 {
		return ctx
	}
	hasPropKey := false
	for k := range meta {
		if strings.EqualFold(k, "traceparent") || strings.EqualFold(k, "tracestate") || strings.EqualFold(k, "baggage") {
			hasPropKey = true
			break
		}
	}
	if !hasPropKey {
		return ctx
	}
	return prop.Extract(ctx, metaCarrier(meta))
}

func isNoopMeterProvider(mp metric.MeterProvider) bool {
	if mp == nil {
		return true
	}
	_, ok := mp.(noopmetric.MeterProvider)
	return ok
}

func safeGetMeta(params sdk.Params) map[string]any {
	if params == nil {
		return nil
	}
	v := reflect.ValueOf(params)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil
	}
	return params.GetMeta()
}

func newOTelReceivingMiddleware(tp trace.TracerProvider, mp metric.MeterProvider, prop propagation.TextMapPropagator) sdk.Middleware {
	if tp == nil {
		tp = nooptrace.NewTracerProvider()
	}
	if prop == nil {
		prop = telemetry.NewPropagator()
	}

	tracer := tp.Tracer(otelScopeName, trace.WithInstrumentationVersion(otelScopeVersion))

	var durationHist metric.Float64Histogram
	recordMetrics := !isNoopMeterProvider(mp)
	if recordMetrics {
		meter := mp.Meter(otelScopeName, metric.WithInstrumentationVersion(otelScopeVersion))
		if h, err := meter.Float64Histogram(
			metricServerOperationDuration,
			metric.WithDescription("MCP request or notification duration as observed on the receiver from the time it was received until the result or ack is sent."),
			metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(mcpDurationBuckets...),
		); err == nil {
			durationHist = h
		} else {
			recordMetrics = false
		}
	}

	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			var params sdk.Params
			if req != nil {
				params = req.GetParams()
			}
			if meta := safeGetMeta(params); len(meta) > 0 {
				ctx = extractMetaContext(ctx, prop, meta)
			}

			var (
				spanName        = method
				operationName   string
				toolName        string
				promptName      string
				resourceURI     string
				protocolVersion string
				sessionID       string
				transport       = networkTransportFromContext(ctx)
			)

			switch p := params.(type) {
			case *sdk.CallToolParamsRaw:
				operationName = "execute_tool"
				if p != nil && p.Name != "" {
					toolName = p.Name
					spanName = method + " " + toolName
				}
			case *sdk.CallToolParams:
				operationName = "execute_tool"
				if p != nil && p.Name != "" {
					toolName = p.Name
					spanName = method + " " + toolName
				}
			case *sdk.ReadResourceParams:
				if p != nil && p.URI != "" {
					resourceURI = p.URI
					spanName = method + " " + resourceURI
				}
			case *sdk.GetPromptParams:
				if p != nil && p.Name != "" {
					promptName = p.Name
					spanName = method + " " + promptName
				}
			case *sdk.InitializeParams:
				if p != nil && p.ProtocolVersion != "" {
					protocolVersion = p.ProtocolVersion
				}
			}

			if req != nil {
				if sess := req.GetSession(); sess != nil {
					sessionID = sess.ID()
				}
				if extra := req.GetExtra(); extra != nil && extra.Header != nil {
					if protocolVersion == "" {
						protocolVersion = extra.Header.Get("MCP-Protocol-Version")
					}
					if transport == "" {
						transport = "tcp"
					}
				}
			}

			var start time.Time
			if recordMetrics {
				start = time.Now()
			}

			ctx, span := tracer.Start(ctx, spanName, trace.WithSpanKind(trace.SpanKindServer))
			defer span.End()

			if span.IsRecording() {
				spanAttrs := make([]attribute.KeyValue, 0, 8)
				spanAttrs = append(spanAttrs, attribute.String(attrMCPMethodName, method))
				if operationName != "" {
					spanAttrs = append(spanAttrs, attribute.String(attrGenAIOperationName, operationName))
				}
				if toolName != "" {
					spanAttrs = append(spanAttrs, attribute.String(attrGenAIToolName, toolName))
				}
				if promptName != "" {
					spanAttrs = append(spanAttrs, attribute.String(attrGenAIPromptName, promptName))
				}
				if resourceURI != "" {
					spanAttrs = append(spanAttrs, attribute.String(attrMCPResourceURI, resourceURI))
				}
				if sessionID != "" {
					spanAttrs = append(spanAttrs, attribute.String(attrMCPSessionID, sessionID))
				}
				if protocolVersion != "" {
					spanAttrs = append(spanAttrs, attribute.String(attrMCPProtocolVersion, protocolVersion))
				}
				if transport != "" {
					spanAttrs = append(spanAttrs, attribute.String(attrNetworkTransport, transport))
				}
				span.SetAttributes(spanAttrs...)
			}

			res, err := next(ctx, method, req)

			var errType string
			if err != nil {
				errType = classifyMCPErrorType(err)
				if span.IsRecording() {
					span.RecordError(err)
					span.SetStatus(codes.Error, err.Error())
					span.SetAttributes(attribute.String(attrErrorType, errType))
				}
			} else if toolRes, ok := res.(*sdk.CallToolResult); ok && toolRes != nil && toolRes.IsError {
				errType = "tool_error"
				if span.IsRecording() {
					msg := "tool execution error"
					if toolErr := toolRes.GetError(); toolErr != nil {
						span.RecordError(toolErr)
						msg = toolErr.Error()
					}
					span.SetStatus(codes.Error, msg)
					span.SetAttributes(attribute.String(attrErrorType, errType))
				}
			}

			if recordMetrics && durationHist != nil {
				metricAttrs := make([]attribute.KeyValue, 0, 7)
				metricAttrs = append(metricAttrs, attribute.String(attrMCPMethodName, method))
				if operationName != "" {
					metricAttrs = append(metricAttrs, attribute.String(attrGenAIOperationName, operationName))
				}
				if toolName != "" {
					metricAttrs = append(metricAttrs, attribute.String(attrGenAIToolName, toolName))
				}
				if promptName != "" {
					metricAttrs = append(metricAttrs, attribute.String(attrGenAIPromptName, promptName))
				}
				if protocolVersion != "" {
					metricAttrs = append(metricAttrs, attribute.String(attrMCPProtocolVersion, protocolVersion))
				}
				if transport != "" {
					metricAttrs = append(metricAttrs, attribute.String(attrNetworkTransport, transport))
				}
				if errType != "" {
					metricAttrs = append(metricAttrs, attribute.String(attrErrorType, errType))
				}
				durationHist.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(metricAttrs...))
			}

			return res, err
		}
	}
}

func classifyMCPErrorType(err error) string {
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) && rpcErr != nil {
		return strconv.FormatInt(rpcErr.Code, 10)
	}
	return fmt.Sprintf("%T", err)
}
