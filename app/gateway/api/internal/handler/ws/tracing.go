package wshandler

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// tracerName is the instrumentation scope shared by every gateway WS span.
const tracerName = "github.com/hellopoisonx/aim/app/gateway/api"

// frameMeta carries the connection and client-frame correlation attributes
// that every span opened while handling a frame repeats. It rides in ctx so
// nested handlers do not have to thread the connection through their
// signatures.
type frameMeta struct {
	connectionID  string
	clientSeq     int64
	hasClientSeq  bool
	clientTraceID string
	refTraceID    string
}

type frameMetaKey struct{}

// withConnectionID stores the per-connection id that ties together every span
// produced for frames on one WebSocket connection.
func withConnectionID(ctx context.Context, id string) context.Context {
	meta, _ := ctx.Value(frameMetaKey{}).(frameMeta)
	meta.connectionID = id

	return context.WithValue(ctx, frameMetaKey{}, meta)
}

// withClientFrame records the metadata of the client frame being handled so
// downstream spans of the same frame can repeat it. traceID is the client's own
// correlation id (WsFrame.trace_id) and refTraceID the trace this frame
// references (WsFrame.ref_trace_id), if any.
func withClientFrame(ctx context.Context, seq int64, traceID, refTraceID string) context.Context {
	meta, _ := ctx.Value(frameMetaKey{}).(frameMeta)
	meta.clientSeq = seq
	meta.hasClientSeq = true
	meta.clientTraceID = traceID
	meta.refTraceID = refTraceID

	return context.WithValue(ctx, frameMetaKey{}, meta)
}

// correlationAttrs returns the correlation attributes carried by ctx.
func correlationAttrs(ctx context.Context) []attribute.KeyValue {
	meta, ok := ctx.Value(frameMetaKey{}).(frameMeta)
	if !ok {
		return nil
	}

	attrs := make([]attribute.KeyValue, 0, 4)
	if meta.connectionID != "" {
		attrs = append(attrs, attribute.String("ws.connection_id", meta.connectionID))
	}
	if meta.hasClientSeq {
		attrs = append(attrs, attribute.Int64("ws.client_seq", meta.clientSeq))
	}
	if meta.clientTraceID != "" {
		attrs = append(attrs, attribute.String("ws.client_trace_id", meta.clientTraceID))
	}
	if meta.refTraceID != "" {
		attrs = append(attrs, attribute.String("ws.ref_trace_id", meta.refTraceID))
	}

	return attrs
}

// startSpan opens a span for one frame-processing step and attaches the
// correlation attributes carried by ctx.
func startSpan(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	opts = append([]trace.SpanStartOption{trace.WithAttributes(correlationAttrs(ctx)...)}, opts...)

	return otel.Tracer(tracerName).Start(ctx, name, opts...)
}
