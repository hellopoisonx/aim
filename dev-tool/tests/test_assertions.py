import json
import unittest

from testsdk import (
    Checks,
    Redactor,
    SdkAssertionError,
    StateTracker,
    TraceRecorder,
)


def _make_checks(fail_fast=False):
    state = StateTracker({"user_id": 7, "password": "state-secret"})
    recorder = TraceRecorder(Redactor(), state)
    checks = Checks(recorder, state, recorder.redactor, fail_fast=fail_fast)
    return checks, recorder, state


class _Response:
    def __init__(self, status_code=200, body=None, headers=None, step=None):
        self.status_code = status_code
        self.body = body
        self.headers = headers or {}
        self.step = step or {}
        self.method = self.step.get("method", "GET")
        self.url = self.step.get("url", "http://x/api")
        self.step_id = self.step.get("seq")
        self.trace_id = self.step.get("trace_id")
        self.curl = self.step.get("curl", "")

    @property
    def api_code(self):
        if isinstance(self.body, dict):
            return self.body.get("code")
        return None

    @property
    def api_message(self):
        if isinstance(self.body, dict):
            return self.body.get("msg")
        return None


class AssertionTests(unittest.TestCase):
    def test_basic_checks(self):
        checks, recorder, _ = _make_checks()
        self.assertTrue(checks.equal(1, 1))
        self.assertFalse(checks.equal(1, 2, "numbers differ"))
        self.assertTrue(checks.not_equal(1, 2))
        self.assertTrue(checks.truthy("x"))
        self.assertTrue(checks.falsy(""))
        self.assertTrue(checks.is_none(None))
        self.assertTrue(checks.is_not_none(0))
        self.assertTrue(checks.contains([1, 2], 2))
        self.assertFalse(checks.contains(1, 2))
        self.assertTrue(checks.not_contains([1, 2], 3))
        self.assertTrue(checks.in_(2, [1, 2]))
        self.assertFalse(checks.in_(3, 1))
        self.assertFalse(checks.fail("forced failure"))
        self.assertEqual(len(checks.failures), 4)
        self.assertFalse(checks.passed)
        self.assertEqual(checks.failures[0].message, "numbers differ")

    def test_record_assert_separates_evidence_and_redacts(self):
        checks, recorder, _ = _make_checks()
        step = recorder.record_http(
            method="POST",
            url="http://x/api?token=abc",
            status=401,
            duration_ms=3.0,
            request_summary={"body": {"password": "req-secret"}},
            response_summary={"body": {"msg": "call 13800138000"}},
            trace_id="t-1",
            state_diff={},
            ok=False,
            curl="curl -X POST 'http://x/api?token=<REDACTED>' -H 'Authorization: Bearer $AIM_ACCESS_TOKEN'",
        )
        checks.status(_Response(401, step=step), 401)
        checks.status(_Response(401, step=step), 200, evidence={"header": "x"})
        self.assertEqual(len(recorder.records), 3)
        assertion_record = recorder.records[-1]
        self.assertEqual(assertion_record["kind"], "assert")
        self.assertEqual(assertion_record["method"], "ASSERT")
        self.assertEqual(assertion_record["step_id"], step["seq"])
        self.assertEqual(assertion_record["trace_id"], "t-1")
        self.assertIn("$AIM_ACCESS_TOKEN", assertion_record["curl"])
        dumped = json.dumps(assertion_record, ensure_ascii=False)
        self.assertNotIn("state-secret", dumped)
        self.assertNotIn("req-secret", dumped)
        self.assertIn("<REDACTED>", dumped)
        failing = checks.failures[0]
        self.assertEqual(failing.step_id, step["seq"])
        self.assertEqual(failing.url, "http://x/api?token=<REDACTED>")
        self.assertIn("$AIM_ACCESS_TOKEN", failing.curl)
        self.assertEqual(failing.failure_summary().count("unexpected HTTP status"), 1)

    def test_soft_and_hard_failure(self):
        checks, _, _ = _make_checks()
        self.assertFalse(checks.equal(1, 2))
        self.assertEqual(len(checks.results), 1)
        with self.assertRaises(SdkAssertionError) as ctx:
            checks.equal(1, 2, hard=True)
        self.assertIn("expected=2", str(ctx.exception))
        self.assertIsNotNone(ctx.exception.result)

        hard_checks, _, _ = _make_checks(fail_fast=True)
        with self.assertRaises(SdkAssertionError):
            hard_checks.truthy(False)

    def test_api_and_header_and_json_field(self):
        checks, _, _ = _make_checks()
        ok_resp = _Response(
            200,
            {"code": 0, "msg": "ok", "body": {"users": [{"id": 5}]}},
            {"Content-Type": "application/json"},
        )
        self.assertTrue(checks.api_ok(ok_resp))
        self.assertTrue(checks.status(ok_resp, (200, 201)))
        self.assertFalse(checks.api_error(ok_resp))
        self.assertTrue(checks.header(ok_resp, "Content-Type", None))
        self.assertTrue(checks.json_field(ok_resp.body, "body.users[0].id", 5))
        self.assertTrue(checks.field(ok_resp.body, "body.users[0].id", 5))
        self.assertFalse(checks.json_field(ok_resp.body, "body.missing", 1))
        self.assertTrue(checks.json_field({"present": 1}, "present"))

        error_resp = _Response(
            429,
            {"code": 42900, "msg": "rate limit"},
            {"Content-Type": "application/json"},
        )
        self.assertFalse(checks.api_ok(error_resp, hard=False))
        self.assertTrue(checks.api_error(error_resp))
        self.assertTrue(checks.api_error(error_resp, code=42900))
        self.assertTrue(checks.api_error(error_resp, http_status=429))
        self.assertTrue(checks.header(error_resp, "content-type", "application/json"))
        self.assertFalse(checks.header(error_resp, "X-Missing"))

    def test_eventually(self):
        checks, _, _ = _make_checks()
        attempts = {"count": 0}

        def ready():
            attempts["count"] += 1
            return attempts["count"] >= 3

        self.assertTrue(
            checks.eventually(ready, timeout=1.0, interval=0.01, description="ready")
        )
        self.assertEqual(attempts["count"], 3)
        self.assertTrue(checks.results[-1].passed)
        self.assertGreaterEqual(
            len(checks.results[-1].evidence["detail"]["attempts"]), 3
        )

        calls = {"count": 0}

        def failing():
            calls["count"] += 1
            raise RuntimeError("not yet")

        self.assertFalse(
            checks.eventually(failing, timeout=0.03, interval=0.01, description="never")
        )
        result = checks.results[-1]
        self.assertFalse(result.passed)
        self.assertIn("not yet", json.dumps(result.evidence, default=str))
        self.assertTrue(
            checks.eventually(
                lambda: (True, {"value": 9}), timeout=0.1, description="tuple"
            )
        )


if __name__ == "__main__":
    unittest.main()
