import json
import os
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from support import LocalHttpServer

from testsdk import Redactor, SDKConfig, StateTracker, TestContext, TestRun


def _routes():
    def ping(request):
        return (
            200,
            {"X-Trace-Id": "trace-ping"},
            {"code": 0, "msg": "ok", "body": {"value": 42}},
        )

    def fail(request):
        return (
            500,
            {"X-Trace-Id": "trace-fail"},
            {
                "code": 50000,
                "msg": "internal 13800138000 password request-secret-password"
                " token super-secret-access-token",
                "body": {},
            },
        )

    return {("GET", "/api/ping"): ping, ("POST", "/api/fail"): fail}


class RunAndReportTests(unittest.TestCase):
    def test_run_artifacts_report_and_redaction(self):
        with tempfile.TemporaryDirectory() as tmp, LocalHttpServer(_routes()) as server:
            with TestRun(
                name="sdk-test",
                artifacts_root=tmp,
                run_id="run-1",
                verbose=False,
            ) as run:
                with TestContext(run, base_url=server.base_url) as ctx:
                    http = ctx.http(token="super-secret-access-token")
                    with ctx.case("passing case") as case:
                        with ctx.trace_step(
                            "seed state",
                            method="STATE",
                            url="state://seed",
                            request_summary={"action": "seed"},
                        ) as step:
                            ctx.state.set("user_id", 7)
                            ctx.state.set("password", "state-secret-13800138000")
                            step["response_summary"] = {"seeded": True}
                        response = http.get("/api/ping")
                        case.api_ok(response)
                        case.status(response, 200)
                        case.json_field(response.data, "value", 42)
                    with ctx.case("failing case") as case:
                        response = http.post(
                            "/api/fail",
                            json={
                                "password": "request-secret-password",
                                "phone": "13800138000",
                                "token": "request-secret-token",
                            },
                        )
                        case.api_ok(response)
                        case.equal(response.status_code, 200, "expected http 200")
                        case.equal(
                            "<script>alert(1)</script>",
                            "safe",
                            message="<b>xss</b>",
                            evidence={"password": "evidence-secret"},
                        )
                    with ctx.case("exception case"):
                        raise RuntimeError("boom 13900139000")

            artifacts = Path(tmp) / "run-1"
            trace_path = artifacts / "trace.jsonl"
            summary_path = artifacts / "summary.md"
            report_path = artifacts / "report.html"
            self.assertTrue(trace_path.exists())
            self.assertTrue(summary_path.exists())
            self.assertTrue(report_path.exists())

            trace_lines = trace_path.read_text(encoding="utf-8").splitlines()
            records = [json.loads(line) for line in trace_lines]
            self.assertGreaterEqual(len(records), 9)
            for record in records:
                for key in (
                    "method",
                    "url",
                    "status",
                    "duration_ms",
                    "request_summary",
                    "response_summary",
                    "trace_id",
                    "state_diff",
                ):
                    self.assertIn(key, record)
            self.assertEqual(run.status, "failed")
            self.assertEqual(len(run.cases), 3)
            self.assertEqual(run.cases[0].status, "passed")
            self.assertEqual(run.cases[1].status, "failed")
            self.assertEqual(run.cases[2].status, "failed")
            seed_record = next(
                record for record in records if record["name"] == "seed state"
            )
            self.assertEqual(seed_record["state_diff"]["added"]["user_id"], 7)
            self.assertEqual(
                seed_record["state_diff"]["added"]["password"], "<REDACTED>"
            )
            ping_record = next(
                record for record in records if record["url"].endswith("/api/ping")
            )
            self.assertEqual(ping_record["trace_id"], "trace-ping")
            self.assertEqual(ping_record["status"], 200)
            self.assertEqual(ping_record["case"], "passing case")
            fail_record = next(
                record for record in records if record["url"].endswith("/api/fail")
            )
            self.assertEqual(fail_record["status"], 500)
            self.assertFalse(fail_record["ok"])

            trace_text = trace_path.read_text(encoding="utf-8")
            summary_text = summary_path.read_text(encoding="utf-8")
            report_text = report_path.read_text(encoding="utf-8")
            for text in (trace_text, summary_text, report_text):
                for secret in (
                    "super-secret-access-token",
                    "state-secret",
                    "request-secret-password",
                    "request-secret-token",
                    "evidence-secret",
                    "13800138000",
                    "13900139000",
                ):
                    self.assertNotIn(secret, text)
            self.assertIn("<REDACTED>", trace_text)
            self.assertIn("# Test Summary: sdk-test", summary_text)
            self.assertIn("Run ID: `run-1`", summary_text)
            self.assertIn("## Failed Cases", summary_text)
            self.assertIn("Root cause:", summary_text)
            self.assertIn("curl -X POST", summary_text)
            self.assertIn("$AIM_ACCESS_TOKEN", summary_text)
            self.assertIn("internal <REDACTED>", summary_text)
            self.assertNotIn("```mermaid", summary_text)

            self.assertTrue(report_text.startswith("<!DOCTYPE html>"))
            self.assertNotIn("<script src", report_text)
            self.assertNotIn("<link", report_text)
            self.assertNotIn("@import", report_text)
            self.assertIn('id="filter-status"', report_text)
            self.assertIn('id="filter-endpoint"', report_text)
            self.assertIn('id="filter-min-duration"', report_text)
            self.assertIn('id="filter-max-duration"', report_text)
            self.assertIn('id="steps-table"', report_text)
            self.assertIn('data-status="500"', report_text)
            self.assertIn(
                'data-endpoint="get ' + server.base_url.lower() + '/api/ping"',
                report_text,
            )
            self.assertIn("Failures", report_text)
            self.assertIn("$AIM_ACCESS_TOKEN", report_text)
            self.assertIn("&lt;script&gt;alert(1)&lt;/script&gt;", report_text)
            self.assertNotIn("<script>alert(1)</script>", report_text)
            self.assertIn("&lt;b&gt;xss&lt;/b&gt;", report_text)

            run.finalize()
            self.assertEqual(summary_path.read_text(encoding="utf-8"), summary_text)

    def test_mermaid_only_when_chain_calls_exist(self):
        with tempfile.TemporaryDirectory() as tmp, LocalHttpServer(_routes()) as server:
            with TestRun(
                name="chain",
                artifacts_root=tmp,
                run_id="run-chain",
                verbose=False,
            ) as run:
                with TestContext(run, base_url=server.base_url) as ctx:
                    http = ctx.http()
                    with ctx.case("two calls") as case:
                        first = http.get("/api/ping")
                        second = http.post("/api/fail", json={"a": 1})
                        case.status(first, 200)
                        case.status(second, 500)
            summary_text = (Path(tmp) / "run-chain" / "summary.md").read_text(
                encoding="utf-8"
            )
            report_text = (Path(tmp) / "run-chain" / "report.html").read_text(
                encoding="utf-8"
            )
            self.assertIn("```mermaid", summary_text)
            self.assertIn("sequenceDiagram", summary_text)
            self.assertIn("GET /api/ping", summary_text)
            self.assertIn('class="mermaid"', report_text)

    def test_run_error_and_finalize_on_exception(self):
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(KeyError):
                with TestRun(
                    name="crash", artifacts_root=tmp, run_id="run-crash", verbose=False
                ) as run:
                    run.state.set("password", "crash-secret")
                    raise KeyError("secret crash 13800138000")
            artifacts = Path(tmp) / "run-crash"
            self.assertTrue((artifacts / "trace.jsonl").exists())
            summary = (artifacts / "summary.md").read_text(encoding="utf-8")
            report = (artifacts / "report.html").read_text(encoding="utf-8")
            self.assertIn("FAILED", summary)
            self.assertIn("Run error", summary)
            self.assertIn("KeyError", summary)
            self.assertNotIn("crash-secret", summary + report)
            self.assertNotIn("13800138000", summary + report)
            self.assertIn("run-error", report)

    def test_context_closes_clients_and_default_status_passed(self):
        with tempfile.TemporaryDirectory() as tmp:
            run = TestRun(artifacts_root=tmp, run_id="run-pass", verbose=False)
            ctx = TestContext(run)
            client = ctx.http()
            ws_client = ctx.ws()
            ctx.close()
            self.assertTrue(client.session is not None)
            with run:
                with ctx.case("simple") as case:
                    case.equal(1, 1)
            self.assertEqual(run.status, "passed")
            summary = (Path(tmp) / "run-pass" / "summary.md").read_text(
                encoding="utf-8"
            )
            self.assertIn("**PASSED**", summary)
            self.assertIsNone(ws_client._ws)

    def test_record_event_step_exception_and_verbose_output(self):
        import contextlib
        import io

        with tempfile.TemporaryDirectory() as tmp:
            buffer = io.StringIO()
            with contextlib.redirect_stdout(buffer):
                with TestRun(
                    name="events", artifacts_root=tmp, run_id="run-events", verbose=True
                ) as run:
                    event = run.record_event(
                        "custom event",
                        method="NOTE",
                        url="state://event",
                        request_summary={"password": "event-secret"},
                    )
                    self.assertEqual(event["kind"], "event")
                    with run.case("step exception") as case:
                        with self.assertRaises(ValueError):
                            with run.step("mutating step", method="STATE") as holder:
                                run.state.set("counter", 1)
                                holder["ok"] = False
                                raise ValueError("step failed")
                        case.equal(1, 2)
            output = buffer.getvalue()
            self.assertIn("[", output)
            self.assertIn("Artifacts:", output)
            summary = (Path(tmp) / "run-events" / "summary.md").read_text(
                encoding="utf-8"
            )
            trace = (Path(tmp) / "run-events" / "trace.jsonl").read_text(
                encoding="utf-8"
            )
            self.assertNotIn("event-secret", trace + summary)
            self.assertIn('"counter": 1', trace)
            self.assertIn("FAILED", summary)

    def test_case_trace_context_propagation_and_report(self):
        def trace_echo(request):
            incoming = request["headers"].get("traceparent", "")
            parts = incoming.split("-")
            response_tp = f"00-{parts[1]}-{'1' * 16}-01" if len(parts) == 4 else ""
            headers = {"traceparent": response_tp} if response_tp else {}
            return (
                200,
                headers,
                {"code": 0, "msg": "ok", "body": {"traceparent": incoming}},
            )

        routes = {("GET", "/api/trace"): trace_echo}
        with tempfile.TemporaryDirectory() as tmp, LocalHttpServer(routes) as server:
            with TestRun(
                name="trace-run",
                artifacts_root=tmp,
                run_id="run-trace",
                verbose=False,
            ) as run:
                with TestContext(run, base_url=server.base_url) as ctx:
                    with ctx.case("traced case") as case:
                        http = ctx.http()
                        first = http.get("/api/trace")
                        second = http.get("/api/trace")
                        case.api_ok(first)
                        case.api_ok(second)
                        self.assertTrue(
                            ctx.tempo_trace_url(
                                run.cases[0].trace_id if run.cases else ""
                            )
                            is not None
                        )
            case_result = run.cases[0]
            self.assertRegex(case_result.trace_id, r"^[0-9a-f]{32}$")
            records = [
                json.loads(line)
                for line in (Path(tmp) / "run-trace" / "trace.jsonl")
                .read_text(encoding="utf-8")
                .splitlines()
            ]
            call_records = [
                record
                for record in records
                if record["kind"] == "http" and record["url"].endswith("/api/trace")
            ]
            self.assertEqual(len(call_records), 2)
            for record in call_records:
                self.assertEqual(record["trace_id"], case_result.trace_id)
                self.assertTrue(
                    record["request_summary"]["headers"]["traceparent"].startswith(
                        f"00-{case_result.trace_id}-"
                    )
                )
            self.assertNotEqual(
                call_records[0]["request_summary"]["headers"]["traceparent"].split("-")[
                    2
                ],
                call_records[1]["request_summary"]["headers"]["traceparent"].split("-")[
                    2
                ],
            )
            summary = (Path(tmp) / "run-trace" / "summary.md").read_text(
                encoding="utf-8"
            )
            report = (Path(tmp) / "run-trace" / "report.html").read_text(
                encoding="utf-8"
            )
            self.assertIn(case_result.trace_id, summary)
            self.assertIn(case_result.trace_id, report)
            self.assertIn(
                "| Case | Status | Duration (ms) | Checks | Trace ID | Error |", summary
            )
            self.assertIn("<th>Trace ID</th>", report)

    def test_config_from_env(self):
        with mock.patch.dict(
            os.environ,
            {
                "AIM_GATEWAY_HTTP": "http://example:1",
                "AIM_GATEWAY_WS": "ws://example:2/ws",
                "AIM_TEST_ARTIFACTS": "/tmp/custom-artifacts",
                "AIM_TEST_TIMEOUT": "3.5",
            },
            clear=False,
        ):
            config = SDKConfig.from_env()
            self.assertEqual(config.base_url, "http://example:1")
            self.assertEqual(config.ws_url, "ws://example:2/ws")
            self.assertEqual(config.artifacts_root, "/tmp/custom-artifacts")
            self.assertEqual(config.timeout, 3.5)
        config = SDKConfig.from_env(base_url="http://override")
        self.assertEqual(config.base_url, "http://override")
        self.assertTrue(bool(StateTracker()))
        self.assertTrue(bool(Redactor()))


if __name__ == "__main__":
    unittest.main()
