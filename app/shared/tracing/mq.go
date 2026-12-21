package tracing

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/hellopoisonx/aim/app/shared/tracing"

// TraceContextFields carries W3C trace context through transports that do not expose message headers.
type TraceContextFields struct {
	TraceParent string `json:"traceparent,omitempty"`
	TraceState  string `json:"tracestate,omitempty"`
}

func InjectTraceContext(ctx context.Context) TraceContextFields {
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)

	return TraceContextFields{
		TraceParent: carrier.Get("traceparent"),
		TraceState:  carrier.Get("tracestate"),
	}
}

func ExtractTraceContext(ctx context.Context, fields TraceContextFields) context.Context {
	carrier := propagation.MapCarrier{}
	if fields.TraceParent != "" {
		carrier.Set("traceparent", fields.TraceParent)
	}

	if fields.TraceState != "" {
		carrier.Set("tracestate", fields.TraceState)
	}

	return propagation.TraceContext{}.Extract(ctx, carrier)
}

// TraceIDFromContext returns the W3C trace id of the active span in ctx, or ""
// when ctx carries no valid span context.
func TraceIDFromContext(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return ""
	}

	return sc.TraceID().String()
}

// ContextWithTraceID returns a copy of ctx whose active remote span context
// carries traceID without a known parent span, so spans started from ctx
// continue that trace. The bool reports whether traceID was a valid W3C trace
// id; on failure ctx is returned unchanged.
func ContextWithTraceID(ctx context.Context, traceIDHex string) (context.Context, bool) {
	traceID, err := trace.TraceIDFromHex(strings.TrimSpace(traceIDHex))
	if err != nil || !traceID.IsValid() {
		return ctx, false
	}

	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     syntheticSpanID(traceID),
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})

	return trace.ContextWithSpanContext(ctx, sc), true
}

// syntheticSpanID derives a stable non-zero placeholder parent span id from
// traceID, so continuations of one trace share a single missing parent span.
func syntheticSpanID(traceID trace.TraceID) trace.SpanID {
	var spanID trace.SpanID
	copy(spanID[:], traceID[8:16])
	if !spanID.IsValid() {
		spanID[len(spanID)-1] = 1
	}

	return spanID
}

// DetachSpanContext returns a copy of ctx that preserves cancellation, deadlines,
// baggage and other values, but clears the active span context.
//
// Use this for long-lived transports (for example, a WebSocket session after the
// HTTP upgrade is complete) before creating short-lived per-message spans. This
// avoids exporting spans whose parent is the still-open upgrade/request span;
// some tracing backends delay or warn about children whose parent has not been
// exported yet.
func DetachSpanContext(ctx context.Context) context.Context {
	return trace.ContextWithSpanContext(ctx, trace.SpanContext{})
}

// StartMQConsumerSpan opens a consumer span for a broker message.
func StartMQConsumerSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return otel.Tracer(tracerName).Start(ctx, name, trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(attrs...))
}

// StartMQProducerSpan opens a producer span for a broker message.
func StartMQProducerSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return otel.Tracer(tracerName).Start(ctx, name, trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(attrs...))
}

// StartClientSpan opens a client span for an outbound call.
func StartClientSpan(ctx context.Context, tracerName, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return otel.Tracer(tracerName).Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
}

func RecordSpanError(span trace.Span, err error) {
	if span == nil || err == nil {
		return
	}

	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}
