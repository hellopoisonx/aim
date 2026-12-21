import json
import os
import tempfile
import threading
import time
import unittest
from pathlib import Path

from support import LocalHttpServer

from testsdk import (
    SKIP_METRICS,
    AccountStore,
    BenchmarkArtifacts,
    HttpClient,
    LoadGenerator,
    MetricsCollector,
    MetricsSnapshot,
    MuteContext,
    RateLimiter,
    ReportPrinter,
    SdkApiError,
    SDKConfig,
    TestContext,
    TestRun,
    TokenBucket,
    UserSendPacer,
    ensure_api_ok,
    latency_stats,
    login_account,
    logout_account,
    percentile,
    refresh_account,
    register_account,
    register_and_login,
    save_report,
)


def _auth_routes():
    def register(request):
        body = request["json"] or {}
        if body.get("email") == "dup@example.com":
            return 409, {}, {"code": 1003, "msg": "user already exists", "body": {}}
        return 200, {}, {"code": 0, "msg": "ok", "body": {"user_id": 11}}

    def login(request):
        body = request["json"] or {}
        if body.get("password") == "wrong":
            return 401, {}, {"code": 1001, "msg": "invalid credentials", "body": {}}
        return (
            200,
            {},
            {
                "code": 0,
                "msg": "ok",
                "body": {
                    "user_id": 11,
                    "access_token": "access-secret-token",
                    "refresh_token": "refresh-secret-token",
                    "expires_at": 4102444800,
                },
            },
        )

    def refresh(request):
        return (
            200,
            {},
            {
                "code": 0,
                "msg": "ok",
                "body": {
                    "access_token": "new-access-secret",
                    "refresh_token": "new-refresh-secret",
                    "expires_at": 4102444801,
                    "user_id": 11,
                },
            },
        )

    def logout(request):
        return 200, {}, {"code": 0, "msg": "ok", "body": {"logged_out": True}}

    return {
        ("POST", "/api/auth/register"): register,
        ("POST", "/api/auth/login"): login,
        ("POST", "/api/auth/refresh"): refresh,
        ("POST", "/api/auth/logout"): logout,
    }


class AccountTests(unittest.TestCase):
    def test_account_store_and_helpers(self):
        with tempfile.TemporaryDirectory() as tmp, LocalHttpServer(
            _auth_routes()
        ) as server:
            store = AccountStore(tmp)
            store_root = store.root
            self.assertEqual(store_root, Path(tmp))
            self.assertEqual(store.profiles(), [])
            empty = store.load()
            self.assertEqual(empty.profile, "")
            self.assertTrue(empty.is_expired())
            self.assertEqual(empty.auth_header(), {})
            self.assertEqual(empty.to_state_dict()["access_token"], "")

            with HttpClient(server.base_url, capture=False) as http:
                data = register_account(
                    http, "alice@example.com", "Password123", "Alice", device_id="dev-1"
                )
                self.assertEqual(data["user_id"], 11)
                with self.assertRaises(SdkApiError) as ctx:
                    register_account(http, "dup@example.com", "Password123")
                self.assertEqual(ctx.exception.code, 1003)
                self.assertEqual(ctx.exception.status_code, 409)
                self.assertIn("[1003]", str(ctx.exception))

                account = login_account(
                    http, "alice@example.com", "Password123", device_id="dev-1"
                )
                self.assertEqual(account.user_id, 11)
                self.assertEqual(account.access_token, "access-secret-token")
                self.assertFalse(account.is_expired())
                self.assertEqual(
                    account.auth_header(), {"Authorization": "Bearer access-secret-token"}
                )
                saved = store.save(account, "alice")
                self.assertTrue(saved.exists())
                loaded = store.load("alice")
                self.assertEqual(loaded.access_token, "access-secret-token")
                self.assertEqual(loaded.user_id, 11)
                self.assertEqual(loaded.device_id, "dev-1")
                self.assertEqual(store.profiles(), ["alice"])
                self.assertIn("alice", store.profiles())
                store.save(account)
                self.assertEqual(store.profiles(), ["default", "alice"])

                refreshed = refresh_account(http, account)
                self.assertEqual(refreshed.access_token, "new-access-secret")
                self.assertEqual(refreshed.refresh_token, "new-refresh-secret")
                self.assertEqual(refreshed.expires_at, 4102444801)

                logout_account(http, account)
                self.assertEqual(account.access_token, "")
                self.assertEqual(account.refresh_token, "")

                with self.assertRaises(SdkApiError) as ctx2:
                    refresh_account(http, account)
                self.assertEqual(ctx2.exception.code, "no_refresh_token")

                account2 = register_and_login(
                    http, "bob@example.com", "Password123", "Bob"
                )
                self.assertEqual(account2.username, "Bob")
                self.assertTrue(account2.device_id)

            store.clear("alice")
            self.assertEqual(store.profiles(), ["default"])
            store.clear("missing")

    def test_ensure_api_ok_edges(self):
        with self.assertRaises(SdkApiError) as ctx:
            ensure_api_ok(None)
        self.assertEqual(ctx.exception.code, "no_response")

        class _Resp:
            status_code = 502
            api_code = None
            api_message = None

            def is_api_ok(self):
                return False

        with self.assertRaises(SdkApiError) as ctx2:
            ensure_api_ok(_Resp())
        self.assertEqual(ctx2.exception.code, "http_error")


class BenchTests(unittest.TestCase):
    def test_metrics_and_stats(self):
        self.assertEqual(percentile([], 0.5), 0.0)
        self.assertEqual(percentile([1.0, 2.0, 3.0], 0.5), 2.0)
        stats = latency_stats([0.001, 0.002, 0.003])
        self.assertAlmostEqual(stats["min"], 1.0)
        self.assertAlmostEqual(stats["max"], 3.0)
        self.assertAlmostEqual(stats["p50"], 2.0)
        self.assertAlmostEqual(latency_stats([])["p95"], 0.0)

        collector = MetricsCollector()
        collector.record_success(0.01)
        collector.record_error(0.02, "api_42900")
        snap = collector.snapshot()
        self.assertEqual((snap.total, snap.success, snap.errors), (2, 1, 1))
        self.assertAlmostEqual(snap.error_rate, 0.5)
        self.assertIn("duration_s", ReportPrinter.to_json(snap, "x"))
        summary = ReportPrinter.summary(snap, "demo")
        self.assertIn("DEMO", summary)
        self.assertIn("api_42900", summary)
        self.assertIn("Latency Histogram", summary)
        self.assertTrue(ReportPrinter.build_histogram([0.02, 2.0]))
        self.assertEqual(ReportPrinter.build_histogram([]), [])
        self.assertIn("req=2", ReportPrinter.progress_line(snap, 10, "lbl"))
        self.assertIn("%", ReportPrinter.progress_line(snap, 4))
        self.assertEqual(ReportPrinter.format_latency(0.5), "500us")
        self.assertEqual(ReportPrinter.format_latency(12.5), "12.5ms")
        self.assertEqual(ReportPrinter.format_latency(1500), "1.50s")
        self.assertEqual(ReportPrinter.format_duration(65), "1m5s")

        other = MetricsCollector()
        other.record_success(0.03)
        collector.merge(other.snapshot())
        self.assertEqual(collector.snapshot().total, 3)
        collector.reset()
        self.assertEqual(collector.snapshot().total, 0)

    def test_rate_limiters_and_pacer(self):
        self.assertTrue(RateLimiter(0).unlimited)
        self.assertEqual(RateLimiter(0).acquire(), 0.0)
        limiter = RateLimiter(1000)
        self.assertEqual(limiter.acquire(), 0.0)
        self.assertGreaterEqual(limiter.acquire(), 0.0)
        ramp = RateLimiter(100, ramp_up_seconds=0.01)
        self.assertGreaterEqual(ramp.acquire(), 0.0)
        bucket = TokenBucket(100)
        self.assertGreaterEqual(bucket.acquire(), 0.0)

        pacer = UserSendPacer(2, window=0.05)
        self.assertEqual(pacer.remaining(1), 2)
        pacer.acquire(1)
        pacer.acquire(1)
        self.assertEqual(pacer.remaining(1), 0)
        started = time.monotonic()
        pacer.acquire(1)
        self.assertGreaterEqual(time.monotonic() - started, 0.04)
        unlimited = UserSendPacer(0)
        unlimited.acquire(1)
        self.assertGreater(unlimited.remaining(1), 1000)

    def test_load_generator_and_reports(self):
        metrics = MetricsCollector()
        counter = {"n": 0}
        lock = threading.Lock()

        def task():
            with lock:
                counter["n"] += 1
                n = counter["n"]
            if n % 4 == 0:
                raise SdkApiError(42900, "rate limit")
            if n % 4 == 1:
                return SKIP_METRICS
            return 0.005

        gen = LoadGenerator(metrics, RateLimiter(), workers=2, verbose=False)
        snap = gen.run(task, total_target=8)
        self.assertEqual(snap.total, 6)
        self.assertEqual(snap.errors, 2)
        self.assertEqual(snap.error_types.get("api_42900"), 2)
        self.assertEqual(snap.success, 4)

        with MuteContext(True) as muted:
            print("hidden")
        self.assertIsNotNone(muted)
        with MuteContext(False):
            pass

        metrics2 = MetricsCollector()
        gen2 = LoadGenerator(metrics2, RateLimiter(), workers=1, verbose=False)
        snap2 = gen2.run(lambda: 0.001, total_target=2)
        self.assertEqual(snap2.success, 2)
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "report.json")
            save_report(snap2, path, "demo")
            data = json.loads(Path(path).read_text(encoding="utf-8"))
            self.assertEqual(data["title"], "demo")
            self.assertEqual(data["total_requests"], 2)

    def test_sdk_context_capture_disabled_end_to_end(self):
        recorder_records = []

        def ping(request):
            return 200, {}, {"code": 0, "msg": "ok", "body": {"ok": True}}

        routes = {("GET", "/api/ping"): ping}
        with tempfile.TemporaryDirectory() as tmp, LocalHttpServer(routes) as server:
            config = SDKConfig(base_url=server.base_url, artifacts_root=tmp)
            with TestRun(name="capture", config=config, verbose=False) as run:
                with TestContext(run) as ctx:
                    http = ctx.http(capture=False)
                    with ctx.case("light") as case:
                        resp = http.get("/api/ping")
                        case.api_ok(resp)
                        self.assertEqual(resp.step, {})
                    self.assertEqual(
                        [r for r in run.recorder.records if r["kind"] in ("http", "ws")],
                        [],
                    )
            self.assertEqual(run.status, "passed")
            recorder_records = [
                r for r in run.recorder.records if r["kind"] in ("http", "ws")
            ]
        self.assertEqual(recorder_records, [])


    def test_extra_paths(self):
        self.assertEqual(ReportPrinter._bar(0, 0), "[" + " " * 30 + "]")
        self.assertIn("req=0", ReportPrinter.progress_line(MetricsSnapshot()))
        zero_rate = RateLimiter(10, ramp_up_seconds=5)
        self.assertGreaterEqual(zero_rate.acquire(), 0.0)
        zero_rate._target_rps = 100
        time.sleep(0.01)
        zero_rate._update_rate()
        self.assertGreater(zero_rate.acquire(), 0.0)

        hooks = {"pre": 0, "post": 0}

        def pre():
            hooks["pre"] += 1

        def post():
            hooks["post"] += 1

        metrics = MetricsCollector()

        def boom():
            raise ValueError("bad")

        gen = LoadGenerator(metrics, RateLimiter(0), workers=1, verbose=False)
        snap = gen.run(boom, total_target=1, pre_hook=pre, post_hook=post)
        self.assertEqual(snap.error_types.get("ValueError"), 1)
        self.assertEqual(hooks, {"pre": 1, "post": 1})

        # verbose + progress path, plus duration-bound loop
        metrics2 = MetricsCollector()
        gen2 = LoadGenerator(
            metrics2, RateLimiter(0), workers=1, duration=0.05, verbose=True
        )
        snap2 = gen2.run(lambda: (time.sleep(0.01) or 0.01), total_target=0)
        self.assertEqual(snap2.errors, 0)
        self.assertGreaterEqual(snap2.success, 1)

        with MuteContext(True, mute_stderr=True):
            print("muted")

    def test_response_secrets_are_redacted_in_assertions(self):
        def secret(request):
            return (
                200,
                {"Set-Cookie": "sid=response-cookie"},
                {
                    "code": 0,
                    "msg": "ok",
                    "body": {
                        "plaintext_token": "response-secret-token",
                        "nested": {"password": "nested-secret-password"},
                    },
                },
            )

        with tempfile.TemporaryDirectory() as tmp, LocalHttpServer(
            {("GET", "/api/secret"): secret}
        ) as server:
            with TestRun(name="resp-secret", artifacts_root=tmp, verbose=False) as run:
                with TestContext(run, base_url=server.base_url) as ctx:
                    http = ctx.http()
                    with ctx.case("leak check") as case:
                        resp = http.get("/api/secret")
                        case.truthy(
                            resp.data["plaintext_token"],
                            evidence={"echo": resp.data},
                        )
            artifacts = Path(tmp) / run.run_id
            trace = (artifacts / "trace.jsonl").read_text(encoding="utf-8")
            summary = (artifacts / "summary.md").read_text(encoding="utf-8")
            report = (artifacts / "report.html").read_text(encoding="utf-8")
            for text in (trace, summary, report):
                for value in (
                    "response-secret-token",
                    "nested-secret-password",
                    "response-cookie",
                ):
                    self.assertNotIn(value, text)
            self.assertIn("<REDACTED>", trace)

    def test_many_checks_are_not_truncated(self):
        def ping(request):
            return 200, {}, {"code": 0, "msg": "ok", "body": {"ok": True}}

        with tempfile.TemporaryDirectory() as tmp, LocalHttpServer(
            {("GET", "/api/ping"): ping}
        ) as server:
            with TestRun(name="many-checks", artifacts_root=tmp, verbose=False) as run:
                with TestContext(run, base_url=server.base_url) as ctx:
                    with ctx.case("many") as case:
                        for index in range(60):
                            case.equal(index, index, f"check {index}")
            self.assertEqual(len(run.cases[0].checks), 60)
            artifacts = Path(tmp) / run.run_id
            summary = (artifacts / "summary.md").read_text(encoding="utf-8")
            report = (artifacts / "report.html").read_text(encoding="utf-8")
            self.assertIn("60 passed / 60 total", summary)
            self.assertIn("60/60", report)

    def test_benchmark_artifacts_writer(self):
        with tempfile.TemporaryDirectory() as tmp:
            writer = BenchmarkArtifacts(
                "bench:demo", artifacts_root=tmp, run_id="run-bench", verbose=False
            )
            writer.add_event(
                "setup",
                request_summary={"users": 2},
                response_summary={"ready": 2},
                duration_ms=5.0,
            )
            writer.add_stage(
                "stage 1",
                {"total_requests": 10, "success": 10, "errors": 0, "duration_s": 0.5},
                metadata={"password": "artifact-secret", "users": 2},
            )
            paths = writer.finalize()
            self.assertEqual(Path(paths["dir"]), Path(tmp) / "run-bench")
            for key in ("trace", "summary", "report"):
                self.assertTrue(Path(paths[key]).exists())
            records = [
                json.loads(line)
                for line in Path(paths["trace"]).read_text(encoding="utf-8").splitlines()
            ]
            self.assertEqual(len(records), 2)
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
            summary = Path(paths["summary"]).read_text(encoding="utf-8")
            report = Path(paths["report"]).read_text(encoding="utf-8")
            self.assertIn("Cases: 1 passed / 1 total", summary)
            self.assertIn("Checks: 2 passed / 2 total", summary)
            self.assertIn("stage 1", report)
            for text in (
                Path(paths["trace"]).read_text(encoding="utf-8"),
                summary,
                report,
            ):
                self.assertNotIn("artifact-secret", text)

            writer2 = BenchmarkArtifacts(
                "bench:fail", artifacts_root=tmp, run_id="run-fail", verbose=False
            )
            writer2.add_stage(
                "stage bad", {"total_requests": 0, "errors": 1}, error="boom"
            )
            paths2 = writer2.finalize()
            summary2 = Path(paths2["summary"]).read_text(encoding="utf-8")
            self.assertIn("**FAILED**", summary2)
            self.assertIn("Failed Cases", summary2)

if __name__ == "__main__":
    unittest.main()
