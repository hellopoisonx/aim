import base64
import tempfile
import unittest

from support import LocalHttpServer

from testsdk import (
    TempoClient,
    TempoTimeoutError,
    TestContext,
    TestRun,
    parse_tempo_spans,
    tempo_span_names,
)

TRACE_HEX = "4bf92f3577b34da6a3ce929d0e0e4736"
SPAN_HEX = "00f067aa0ba902b7"


def _sample_tempo_payload():
    trace_b64 = base64.b64encode(bytes.fromhex(TRACE_HEX)).decode()
    span_b64 = base64.b64encode(bytes.fromhex(SPAN_HEX)).decode()
    return {
        "batches": [
            {
                "resource": {
                    "attributes": [
                        {"key": "service.name", "value": {"stringValue": "gateway-api"}}
                    ]
                },
                "scopeSpans": [
                    {
                        "scope": {"name": "go-zero"},
                        "spans": [
                            {
                                "traceId": trace_b64,
                                "spanId": span_b64,
                                "parentSpanId": "",
                                "name": "ws.handle_send_message",
                                "attributes": [
                                    {
                                        "key": "ws.client_msg_id",
                                        "value": {"stringValue": "cid-1"},
                                    },
                                    {
                                        "key": "ws.message_id",
                                        "value": {"intValue": "42"},
                                    },
                                    {
                                        "key": "ws.flag",
                                        "value": {"boolValue": True},
                                    },
                                    {
                                        "key": "ws.score",
                                        "value": {"doubleValue": 1.5},
                                    },
                                    {
                                        "key": "ws.tags",
                                        "value": {
                                            "arrayValue": {
                                                "values": [
                                                    {"stringValue": "a"},
                                                    {"intValue": "2"},
                                                ]
                                            }
                                        },
                                    },
                                    {
                                        "key": "ws.kv",
                                        "value": {
                                            "kvlistValue": {
                                                "values": [
                                                    {
                                                        "key": "nested",
                                                        "value": {"stringValue": "v"},
                                                    }
                                                ]
                                            }
                                        },
                                    },
                                ],
                            },
                            {
                                "traceId": TRACE_HEX,
                                "spanId": "span-plain",
                                "parentSpanId": span_b64,
                                "name": "ws.write_frame",
                                "attributes": {"ws.frame_seq": 7},
                            },
                        ],
                    }
                ],
            }
        ]
    }


class TempoParserTests(unittest.TestCase):
    def test_parse_tempo_spans(self):
        spans = parse_tempo_spans(_sample_tempo_payload())
        self.assertEqual(
            tempo_span_names(spans), ["ws.handle_send_message", "ws.write_frame"]
        )
        first, second = spans
        self.assertEqual(first.trace_id, TRACE_HEX)
        self.assertEqual(first.span_id, SPAN_HEX)
        self.assertEqual(first.attr("ws.client_msg_id"), "cid-1")
        self.assertEqual(first.attr("ws.message_id"), 42)
        self.assertEqual(first.attr("ws.flag"), True)
        self.assertEqual(first.attr("ws.score"), 1.5)
        self.assertEqual(first.attr("ws.tags"), ["a", 2])
        self.assertEqual(first.attr("ws.kv"), {"nested": "v"})
        self.assertEqual(first.attr("missing", "default"), "default")
        self.assertEqual(second.attributes, {"ws.frame_seq": 7})
        self.assertEqual(second.parent_span_id, SPAN_HEX)
        self.assertEqual(second.span_id, "span-plain")

    def test_parse_empty_and_malformed(self):
        self.assertEqual(parse_tempo_spans(None), [])
        self.assertEqual(parse_tempo_spans({"traces": []}), [])
        self.assertEqual(
            parse_tempo_spans([{"spans": [{"name": "x", "traceId": "not-base64"}]}])[
                0
            ].trace_id,
            "not-base64",
        )
        self.assertEqual(
            parse_tempo_spans(
                {"spans": [{"name": "y", "spanId": "AAAA", "attributes": []}]}
            )[0].span_id,
            "AAAA",
        )
        self.assertEqual(parse_tempo_spans({"spans": "bad"}), [])


class TempoClientTests(unittest.TestCase):
    def test_get_trace_and_wait_for_trace(self):
        calls = {"count": 0}

        def trace_route(request):
            calls["count"] += 1
            if calls["count"] < 2:
                return 404, {}, {"error": "not found"}
            return 200, {}, _sample_tempo_payload()

        routes = {("GET", f"/api/traces/{TRACE_HEX}"): trace_route}
        with LocalHttpServer(routes) as server:
            client = TempoClient(server.base_url, timeout=2.0)
            self.assertEqual(client.get_trace(TRACE_HEX), [])
            spans = client.wait_for_trace(
                TRACE_HEX,
                timeout=2.0,
                interval=0.01,
                predicate=lambda items: len(items) == 2,
            )
            self.assertEqual(len(spans), 2)
            self.assertEqual(spans[0].name, "ws.handle_send_message")
            client.close()

    def test_wait_for_trace_timeout(self):
        routes = {("GET", f"/api/traces/{TRACE_HEX}"): lambda request: (404, {}, {})}
        with LocalHttpServer(routes) as server:
            client = TempoClient(server.base_url, timeout=1.0)
            with self.assertRaises(TempoTimeoutError) as ctx:
                client.wait_for_trace(TRACE_HEX, timeout=0.05, interval=0.01)
            self.assertEqual(ctx.exception.trace_id, TRACE_HEX)
            self.assertEqual(ctx.exception.spans, [])
            client.close()

    def test_context_tempo_client(self):
        routes = {
            ("GET", f"/api/traces/{TRACE_HEX}"): lambda request: (
                200,
                {},
                _sample_tempo_payload(),
            )
        }
        with tempfile.TemporaryDirectory() as tmp, LocalHttpServer(routes) as server:
            with TestRun(
                name="tempo-ctx",
                artifacts_root=tmp,
                run_id="run-tempo",
                verbose=False,
            ) as run:
                config = run.config
                config.tempo_url = server.base_url
                with TestContext(run, config) as ctx:
                    spans = ctx.tempo().get_trace(TRACE_HEX)
                    self.assertEqual(
                        tempo_span_names(spans),
                        ["ws.handle_send_message", "ws.write_frame"],
                    )
                    self.assertEqual(
                        ctx.tempo_trace_url(TRACE_HEX),
                        f"{server.base_url}/api/traces/{TRACE_HEX}",
                    )
            records = run.recorder.records
            self.assertEqual(
                records[0]["url"], f"{server.base_url}/api/traces/{TRACE_HEX}"
            )
            self.assertIsNone(records[0]["trace_id"])


if __name__ == "__main__":
    unittest.main()
