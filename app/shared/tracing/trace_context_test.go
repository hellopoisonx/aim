package tracing

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

func TestContextWithTraceIDContinuesTrace(t *testing.T) {
	t.Parallel()

	const traceIDHex = "4bf92f3577b34da6a3ce929d0e0e4736"

	ctx, ok := ContextWithTraceID(context.Background(), traceIDHex)
	require.True(t, ok)
	require.Equal(t, traceIDHex, TraceIDFromContext(ctx))

	sc := trace.SpanContextFromContext(ctx)
	require.True(t, sc.IsValid())
	require.True(t, sc.IsRemote())
	require.True(t, sc.IsSampled())

	// 同一 trace 的延续共享稳定的占位父 span，且非零
	other, ok := ContextWithTraceID(context.Background(), traceIDHex)
	require.True(t, ok)
	require.Equal(t, sc.SpanID(), trace.SpanContextFromContext(other).SpanID())
	require.True(t, sc.SpanID().IsValid())
}

func TestContextWithTraceIDRejectsInvalid(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"", "not-a-trace-id", "00000000000000000000000000000000", "1234"} {
		ctx := context.WithValue(context.Background(), struct{}{}, "keep")
		got, ok := ContextWithTraceID(ctx, value)
		require.False(t, ok, "value %q should be rejected", value)
		require.Equal(t, ctx, got)
	}
}

func TestTraceIDFromContextAbsent(t *testing.T) {
	t.Parallel()

	require.Empty(t, TraceIDFromContext(context.Background()))
}
