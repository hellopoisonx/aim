import json
import tempfile
import unittest
from pathlib import Path

from testsdk import Redactor, StateTracker, TraceRecorder, extract_trace_id
from testsdk.trace import (
    get_current_case,
    reset_current_case,
    set_current_case,
)

REQUIRED_TRACE_FIELDS = {
    "method",
    "url",
    "status",
    "duration_ms",
    "request_summary",
    "response_summary",
    "trace_id",
    "state_diff",
}


class StateTests(unittest.TestCase):
    def test_state_operations_and_diff(self):
        state = StateTracker({"a": 1, "token": "secret-token"})
        self.assertTrue(bool(state))
        self.assertIn("a", state)
        self.assertEqual(len(state), 2)
        self.assertEqual(state.get("a"), 1)
        self.assertEqual(state.get("missing", "fallback"), "fallback")
        snapshot = state.snapshot()
        snapshot["a"] = 99
        self.assertEqual(state.get("a"), 1)
        before = state.snapshot()
        state.update({"a": 2, "b": "new"})
        state.remove("token")
        self.assertEqual(state.keys(), ["a", "b"])
        diff = state.diff(before)
        self.assertEqual(diff["added"], {"b": "new"})
        self.assertEqual(diff["removed"], {"token": "secret-token"})
        self.assertEqual(diff["changed"]["a"], {"from": 1, "to": 2})
        self.assertEqual(state.diff(state.snapshot()), {})
        state.clear()
        self.assertEqual(len(state), 0)
        self.assertTrue(bool(state))

    def test_state_copy_on_write(self):
        payload = {"items": [1]}
        state = StateTracker()
        state.set("payload", payload)
        payload["items"].append(2)
        self.assertEqual(state.get("payload"), {"items": [1]})
        got = state.get("payload")
        got["items"].append(3)
        self.assertEqual(state.get("payload"), {"items": [1]})


class TraceTests(unittest.TestCase):
    def test_trace_record_schema_and_redaction(self):
        state = StateTracker({"token": "raw-token"})
        before = state.snapshot()
        state.set("user_id", 7)
        state.set("refresh_token", "raw-refresh-token")
        sink_records = []
        recorder = TraceRecorder(Redactor(), state, sink=sink_records.append)
        record = recorder.record_http(
            method="post",
            url="http://x/api/login?token=query-token&ok=1",
            status=200,
            duration_ms=12.3456,
            request_summary={
                "headers": {
                    "Authorization": "Bearer raw-access",
                    "Cookie": "sid=raw-cookie",
                },
                "body": {"password": "raw-password", "phone": "13800138000"},
            },
            response_summary={
                "body": {"access_token": "resp-token", "msg": "call 13900139000"}
            },
            trace_id="trace-1",
            state_diff=state.diff(before),
            ok=True,
            curl="curl -H 'Authorization: Bearer $AIM_ACCESS_TOKEN' http://x",
        )
        self.assertTrue(REQUIRED_TRACE_FIELDS.issubset(record.keys()))
        self.assertEqual(record["seq"], 1)
        self.assertEqual(record["method"], "POST")
        self.assertEqual(record["status"], 200)
        self.assertEqual(record["duration_ms"], 12.346)
        self.assertEqual(record["trace_id"], "trace-1")
        self.assertEqual(record["state_diff"]["added"]["user_id"], 7)
        self.assertEqual(record["state_diff"]["added"]["refresh_token"], "<REDACTED>")
        self.assertEqual(sink_records, [record])
        dumped = json.dumps(record, ensure_ascii=False)
        for secret in (
            "raw-token",
            "raw-refresh-token",
            "raw-access",
            "raw-cookie",
            "raw-password",
            "13800138000",
            "13900139000",
            "resp-token",
            "query-token",
        ):
            self.assertNotIn(secret, dumped)
        self.assertIn("<REDACTED>", dumped)
        self.assertIn("$AIM_ACCESS_TOKEN", record["curl"])

    def test_trace_helpers_and_write_jsonl(self):
        recorder = TraceRecorder()
        default_record = recorder.record(
            kind="event", name="note", method="get", url="/x", status=None
        )
        self.assertTrue(REQUIRED_TRACE_FIELDS.issubset(default_record.keys()))
        self.assertEqual(default_record["state_diff"], {})
        ws_record = recorder.record_ws(
            direction="send",
            url="ws://x/ws?token=ws-token",
            frame_type="FRAME_TYPE_SEND_MESSAGE",
            frame_seq=3,
            payload={"content": "hello 13800138000"},
            duration_ms=1.0,
        )
        self.assertEqual(ws_record["method"], "WS_SEND")
        self.assertEqual(
            ws_record["request_summary"]["frame_type"], "FRAME_TYPE_SEND_MESSAGE"
        )
        assert_record = recorder.record_assert(
            name="equal",
            passed=False,
            message="bad",
            expected=1,
            actual=2,
            step_id=1,
            method="GET",
            url="/x",
            curl="curl /x",
        )
        self.assertEqual(assert_record["result"], "fail")
        self.assertEqual(assert_record["step_id"], 1)
        self.assertEqual(assert_record["ok"], False)
        self.assertEqual(recorder.last_call()["method"], "WS_SEND")
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "trace.jsonl"
            recorder.write_jsonl(str(path))
            lines = [
                json.loads(line)
                for line in path.read_text(encoding="utf-8").splitlines()
            ]
            self.assertEqual(len(lines), 3)

    def test_current_case_context(self):
        recorder = TraceRecorder()
        self.assertEqual(get_current_case(), "")
        token = set_current_case("case-a")
        try:
            record = recorder.record(kind="event", name="x")
            self.assertEqual(record["case"], "case-a")
            self.assertEqual(recorder.current_case, "case-a")
        finally:
            reset_current_case(token)
        self.assertEqual(recorder.record(kind="event", name="y")["case"], "")

    def test_extract_trace_id(self):
        self.assertEqual(extract_trace_id({"X-Trace-Id": "abc"}), "abc")
        self.assertEqual(extract_trace_id({"x-request-id": "req-1"}), "req-1")
        self.assertEqual(
            extract_trace_id(
                {
                    "traceparent": "00-0123456789abcdef0123456789abcdef-00f067aa0ba902b7-01"
                }
            ),
            "0123456789abcdef0123456789abcdef",
        )
        self.assertEqual(extract_trace_id({"traceparent": "odd"}), "odd")
        self.assertIsNone(extract_trace_id({}))
        self.assertIsNone(extract_trace_id(None))


if __name__ == "__main__":
    unittest.main()
