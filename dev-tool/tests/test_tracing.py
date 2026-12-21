import unittest

from testsdk import (
    Redactor,
    StateTracker,
    TraceContext,
    TraceRecorder,
    apply_trace_headers,
    current_trace_context,
    normalize_trace_id,
    reset_trace_context,
    set_trace_context,
    tempo_trace_url,
    trace_context_from_headers,
)


class TraceContextTests(unittest.TestCase):
    def test_new_root_child_and_headers(self):
        root = TraceContext.new_root(tracestate="vendor=aim")
        self.assertRegex(root.trace_id, r"^[0-9a-f]{32}$")
        self.assertRegex(root.span_id, r"^[0-9a-f]{16}$")
        self.assertEqual(root.traceparent, f"00-{root.trace_id}-{root.span_id}-01")
        self.assertEqual(
            root.headers(),
            {"traceparent": root.traceparent, "tracestate": "vendor=aim"},
        )
        child = root.child()
        self.assertEqual(child.trace_id, root.trace_id)
        self.assertNotEqual(child.span_id, root.span_id)
        self.assertIn("trace_id", root.to_dict())
        other = TraceContext.new_root()
        self.assertNotEqual(other.trace_id, root.trace_id)

    def test_from_traceparent_validation(self):
        raw = "00-4BF92F3577B34DA6A3CE929D0E0E4736-00F067AA0BA902B7-01"
        ctx = TraceContext.from_traceparent(raw, tracestate="vendor=aim")
        self.assertEqual(ctx.trace_id, "4bf92f3577b34da6a3ce929d0e0e4736")
        self.assertEqual(ctx.span_id, "00f067aa0ba902b7")
        self.assertEqual(ctx.trace_flags, "01")
        self.assertEqual(ctx.tracestate, "vendor=aim")
        for invalid in (
            "not-a-traceparent",
            "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
            "00-00000000000000000000000000000000-00f067aa0ba902b7-01",
            "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
        ):
            with self.assertRaises(ValueError):
                TraceContext.from_traceparent(invalid)

    def test_for_trace_id_and_normalize(self):
        trace_id = "4bf92f3577b34da6a3ce929d0e0e4736"
        self.assertEqual(normalize_trace_id(trace_id), trace_id)
        self.assertEqual(normalize_trace_id(trace_id.upper()), trace_id)
        self.assertIsNone(normalize_trace_id("0" * 32))
        self.assertIsNone(normalize_trace_id("not-a-trace-id"))
        self.assertIsNone(normalize_trace_id(None))
        ctx = TraceContext.for_trace_id(trace_id, tracestate="vendor=aim")
        self.assertEqual(ctx.trace_id, trace_id)
        self.assertEqual(ctx.tracestate, "vendor=aim")
        self.assertRegex(ctx.span_id, r"^[0-9a-f]{16}$")
        with self.assertRaises(ValueError):
            TraceContext.for_trace_id("bad")

    def test_headers_helpers(self):
        ctx = TraceContext.new_root()
        parsed = trace_context_from_headers(
            {"Traceparent": ctx.traceparent, "Tracestate": "vendor=aim"}
        )
        self.assertIsNotNone(parsed)
        self.assertEqual(parsed.trace_id, ctx.trace_id)
        self.assertEqual(parsed.tracestate, "vendor=aim")
        self.assertIsNone(trace_context_from_headers({"traceparent": "invalid"}))
        self.assertIsNone(trace_context_from_headers(None))

        headers, injected = apply_trace_headers({}, ctx)
        self.assertIsNotNone(injected)
        self.assertEqual(injected.trace_id, ctx.trace_id)
        self.assertNotEqual(injected.span_id, ctx.span_id)
        self.assertEqual(headers["traceparent"], injected.traceparent)

        existing_headers, existing = apply_trace_headers(
            {"traceparent": ctx.traceparent}, TraceContext.new_root()
        )
        self.assertEqual(existing.trace_id, ctx.trace_id)
        self.assertEqual(existing_headers["traceparent"], ctx.traceparent)

        invalid_headers, no_context = apply_trace_headers(
            {"traceparent": "invalid"}, ctx
        )
        self.assertEqual(invalid_headers, {"traceparent": "invalid"})
        self.assertIsNone(no_context)

        untouched, no_context = apply_trace_headers({}, None)
        self.assertEqual(untouched, {})
        self.assertIsNone(no_context)

        state_headers, no_context = apply_trace_headers({"tracestate": "x=1"}, ctx)
        self.assertEqual(state_headers, {"tracestate": "x=1"})
        self.assertIsNone(no_context)

    def test_context_var_and_recorder_default(self):
        self.assertIsNone(current_trace_context())
        root = TraceContext.new_root()
        token = set_trace_context(root)
        try:
            self.assertEqual(current_trace_context().trace_id, root.trace_id)
            recorder = TraceRecorder(Redactor(), StateTracker())
            recorder.default_trace_context = TraceContext.new_root()
            self.assertEqual(recorder.current_trace_context().trace_id, root.trace_id)
        finally:
            reset_trace_context(token)
        self.assertIsNone(current_trace_context())
        recorder = TraceRecorder(Redactor(), StateTracker())
        default = TraceContext.new_root()
        recorder.default_trace_context = default
        self.assertEqual(recorder.current_trace_context().trace_id, default.trace_id)

    def test_tempo_url(self):
        self.assertEqual(
            tempo_trace_url("abc", "http://127.0.0.1:3200/"),
            "http://127.0.0.1:3200/api/traces/abc",
        )
        self.assertEqual(tempo_trace_url(""), "")
        self.assertEqual(tempo_trace_url("abc"), "http://127.0.0.1:3200/api/traces/abc")


if __name__ == "__main__":
    unittest.main()
