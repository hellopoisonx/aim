import json
import socket
import unittest

import requests
from support import LocalHttpServer

from testsdk import (
    HttpClient,
    Redactor,
    StateTracker,
    TraceContext,
    TraceRecorder,
    build_curl,
)


class _Token:
    def __init__(self, access_token):
        self.access_token = access_token

    def auth_header(self):
        return {"Authorization": f"Bearer {self.access_token}"}


class _MutatingSession(requests.Session):
    def __init__(self, state):
        super().__init__()
        self.state = state

    def request(self, *args, **kwargs):
        response = super().request(*args, **kwargs)
        self.state.set("user_id", 7)
        return response


class HttpClientTests(unittest.TestCase):
    @staticmethod
    def _routes():
        def login(request):
            body = request["json"] or {}
            return (
                200,
                {"X-Trace-Id": "trace-abc-123", "Set-Cookie": "sid=secret-cookie"},
                {
                    "code": 0,
                    "msg": "ok",
                    "body": {
                        "user_id": 7,
                        "access_token": "raw-access-token-abc",
                        "refresh_token": "raw-refresh-token-xyz",
                        "phone": "13800138000",
                        "echo": body,
                    },
                },
            )

        def error(request):
            return 429, {}, {"code": 42900, "msg": "rate limit", "body": {}}

        def raw(request):
            return 200, {"Content-Type": "text/plain"}, "plain text"

        def echo(request):
            return (
                200,
                {
                    "traceparent": "00-0123456789abcdef0123456789abcdef-00f067aa0ba902b7-01"
                },
                {
                    "code": 0,
                    "msg": "ok",
                    "body": {"query": request["query"], "method": request["method"]},
                },
            )

        return {
            ("POST", "/api/login"): login,
            ("GET", "/api/error"): error,
            ("GET", "/api/text"): raw,
            ("GET", "/api/echo"): echo,
        }

    def test_auth_headers_variants(self):
        from testsdk.auth import auth_headers

        self.assertEqual(auth_headers(None), {})
        self.assertEqual(auth_headers("abc"), {"Authorization": "Bearer abc"})

        class _Access:
            access_token = "def"

        self.assertEqual(auth_headers(_Access()), {"Authorization": "Bearer def"})
        self.assertEqual(auth_headers(lambda: {"X-Token": "1"}), {"X-Token": "1"})
        self.assertEqual(auth_headers(object()), {})

    def test_http_methods_context_manager_and_set_token(self):
        state = StateTracker()
        recorder = TraceRecorder(Redactor(), state)
        routes = self._routes()
        routes[("*", "/api/method")] = lambda request: (
            200,
            {},
            {"code": 0, "msg": "ok", "body": {"method": request["method"]}},
        )
        with LocalHttpServer(routes) as server:
            with HttpClient(
                server.base_url,
                recorder=recorder,
                state=state,
                token="first-token",
            ) as client:
                client.set_token("second-token")
                for method in ("put", "patch", "delete", "get"):
                    response = getattr(client, method)(
                        "/api/method", data="raw-body" if method != "get" else None
                    )
                    self.assertEqual(response.data["method"], method.upper())
                self.assertEqual(
                    server.requests[-1]["headers"]["authorization"],
                    "Bearer second-token",
                )
            self.assertIn("set_token", HttpClient.set_token.__name__)

    def test_http_tracing_redaction_and_response(self):
        state = StateTracker({"password": "state-password"})
        recorder = TraceRecorder(Redactor(), state)
        with LocalHttpServer(self._routes()) as server:
            client = HttpClient(
                server.base_url,
                recorder=recorder,
                state=state,
                token=_Token("super-secret-token"),
                headers={"X-Client": "sdk-test"},
                timeout=5.0,
            )
            response = client.post(
                "/api/login",
                json={
                    "email": "alice@example.com",
                    "password": "super-secret-password",
                    "phone": "13800138000",
                },
                params={"token": "query-secret"},
            )
            self.assertEqual(response.status_code, 200)
            self.assertTrue(response.ok)
            self.assertTrue(response.is_api_ok())
            self.assertEqual(response.api_code, 0)
            self.assertEqual(response.api_message, "ok")
            self.assertEqual(response.data["user_id"], 7)
            self.assertEqual(response.data["access_token"], "raw-access-token-abc")
            self.assertEqual(response.header("x-trace-id"), "trace-abc-123")
            self.assertEqual(response.trace_id, "trace-abc-123")
            self.assertEqual(response.json()["code"], 0)
            self.assertEqual(response.step_id, 1)
            self.assertEqual(response.method, "POST")
            self.assertIn("$AIM_ACCESS_TOKEN", response.curl)
            self.assertIn("$AIM_ACCESS_TOKEN", response.step["curl"])
            self.assertIsNone(response.error)
            self.assertEqual(len(recorder.records), 1)
            record = recorder.records[0]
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
            self.assertEqual(record["kind"], "http")
            self.assertEqual(record["method"], "POST")
            self.assertEqual(record["status"], 200)
            self.assertEqual(record["trace_id"], "trace-abc-123")
            self.assertEqual(record["state_diff"], {})
            self.assertTrue(record["ok"])
            dumped = json.dumps(record, ensure_ascii=False)
            for secret in (
                "super-secret-token",
                "super-secret-password",
                "13800138000",
                "query-secret",
                "raw-access-token-abc",
                "raw-refresh-token-xyz",
                "secret-cookie",
                "state-password",
            ):
                self.assertNotIn(secret, dumped)
            self.assertIn("<REDACTED>", dumped)
            self.assertIn("$AIM_ACCESS_TOKEN", record["curl"])
            self.assertNotIn("super-secret-token", record["curl"])
            self.assertNotIn("super-secret-password", record["curl"])
            client.close()

    def test_http_error_and_text_responses(self):
        recorder = TraceRecorder()
        with LocalHttpServer(self._routes()) as server:
            client = HttpClient(server.base_url, recorder=recorder, timeout=5.0)
            error_response = client.get("/api/error")
            self.assertEqual(error_response.status_code, 429)
            self.assertFalse(error_response.ok)
            self.assertFalse(error_response.is_api_ok())
            self.assertEqual(error_response.api_code, 42900)
            self.assertEqual(recorder.records[0]["status"], 429)
            self.assertFalse(recorder.records[0]["ok"])

            text_response = client.get("/api/text")
            self.assertEqual(text_response.body, "plain text")
            self.assertEqual(text_response.api_code, None)
            self.assertEqual(
                recorder.records[1]["response_summary"]["body"], "plain text"
            )

            echo_response = client.get("/api/echo", params={"a": 1})
            self.assertEqual(echo_response.trace_id, "0123456789abcdef0123456789abcdef")
            self.assertEqual(echo_response.data["query"], {"a": ["1"]})
            client.close()

    def test_network_error_is_traced_and_reraised(self):
        recorder = TraceRecorder()
        sock = socket.socket()
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        sock.close()
        client = HttpClient(
            f"http://127.0.0.1:{port}",
            recorder=recorder,
            token="secret-token",
            timeout=1.0,
        )
        with self.assertRaises(Exception) as ctx:
            client.post("/api/x", json={"password": "secret-password"})
        self.assertTrue(hasattr(ctx.exception, "sdk_step"))
        self.assertEqual(len(recorder.records), 1)
        record = recorder.records[0]
        self.assertEqual(record["kind"], "http")
        self.assertIsNone(record["status"])
        self.assertFalse(record["ok"])
        self.assertIsNotNone(record["error"])
        self.assertIn("curl -X POST", record["curl"])
        dumped = json.dumps(record, ensure_ascii=False)
        self.assertNotIn("secret-token", dumped)
        self.assertNotIn("secret-password", dumped)
        client.close()

    def test_state_diff_and_returned_step_id(self):
        state = StateTracker()
        recorder = TraceRecorder(Redactor(), state)
        with LocalHttpServer(self._routes()) as server:
            client = HttpClient(
                server.base_url,
                recorder=recorder,
                state=state,
                session=_MutatingSession(state),
                timeout=5.0,
            )
            response = client.get("/api/text")
            self.assertEqual(response.step["state_diff"]["added"]["user_id"], 7)
            client.close()

    def test_tracecontext_propagation_and_override(self):
        state = StateTracker()
        recorder = TraceRecorder(Redactor(), state)
        root = TraceContext.new_root(tracestate="vendor=aim")
        recorder.default_trace_context = root

        def echo_trace(request):
            incoming = request["headers"].get("traceparent", "")
            parts = incoming.split("-")
            response_tp = ""
            if len(parts) == 4:
                response_tp = f"00-{parts[1]}-{'1' * 16}-01"
            headers = {}
            if response_tp:
                headers["traceparent"] = response_tp
            return (
                200,
                headers,
                {
                    "code": 0,
                    "msg": "ok",
                    "body": {
                        "traceparent": incoming,
                        "tracestate": request["headers"].get("tracestate", ""),
                    },
                },
            )

        routes = self._routes()
        routes[("GET", "/api/trace")] = echo_trace
        with LocalHttpServer(routes) as server:
            client = HttpClient(
                server.base_url,
                recorder=recorder,
                state=state,
                timeout=5.0,
            )
            first = client.get("/api/trace")
            second = client.get("/api/trace")
            self.assertEqual(first.trace_id, root.trace_id)
            self.assertEqual(second.trace_id, root.trace_id)
            first_traceparent = first.data["traceparent"]
            second_traceparent = second.data["traceparent"]
            self.assertTrue(first_traceparent.startswith(f"00-{root.trace_id}-"))
            self.assertTrue(second_traceparent.startswith(f"00-{root.trace_id}-"))
            self.assertNotEqual(
                first_traceparent.split("-")[2], second_traceparent.split("-")[2]
            )
            self.assertEqual(first.data["tracestate"], "vendor=aim")
            self.assertIn("traceparent", recorder.records[0]["curl"])
            self.assertEqual(
                recorder.records[0]["request_summary"]["headers"]["traceparent"],
                first_traceparent,
            )
            self.assertEqual(
                recorder.records[0]["response_summary"]["headers"]["traceparent"],
                first.trace_id and f"00-{root.trace_id}-{'1' * 16}-01",
            )

            explicit = TraceContext.new_root()
            response = client.get(
                "/api/trace",
                headers={"Traceparent": explicit.traceparent},
            )
            self.assertEqual(response.trace_id, explicit.trace_id)
            self.assertEqual(response.data["traceparent"], explicit.traceparent)

            invalid = client.get("/api/trace", headers={"traceparent": "invalid"})
            self.assertEqual(invalid.data["traceparent"], "invalid")
            self.assertIsNone(invalid.trace_id)

            no_trace = client.get("/api/trace", propagate_trace=False)
            self.assertEqual(no_trace.data["traceparent"], "")
            self.assertIsNone(no_trace.trace_id)
            client.close()

    def test_build_curl(self):
        redactor = Redactor()
        curl = build_curl(
            "post",
            "http://127.0.0.1:8888/api/x?token=old&ok=1",
            {
                "Authorization": "Bearer secret",
                "Cookie": "sid=1",
                "Content-Type": "application/json",
                "X-Phone": "13800138000",
                "Content-Length": "10",
            },
            {"password": "pw", "phone": "13800138000", "name": "alice"},
            redactor=redactor,
            body_is_json=True,
        )
        self.assertIn("curl -X POST", curl)
        self.assertIn("Authorization: Bearer $AIM_ACCESS_TOKEN", curl)
        self.assertIn("Cookie: $AIM_COOKIE", curl)
        self.assertNotIn("secret", curl)
        self.assertNotIn("13800138000", curl)
        self.assertIn("<REDACTED>", curl)
        self.assertNotIn("Content-Length", curl)
        self.assertIn("ok=1", curl)
        self.assertIn("token=<REDACTED>", curl)

        form_curl = build_curl(
            "POST", "http://x/api", {}, {"a": "b"}, redactor=redactor
        )
        self.assertIn("--data-raw", form_curl)
        raw_curl = build_curl(
            "POST", "http://x/api", {}, b"hi 13800138000", redactor=redactor
        )
        self.assertIn("<REDACTED>", raw_curl)


if __name__ == "__main__":
    unittest.main()
