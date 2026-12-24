import json
import unittest

import requests
from support import LocalHttpServer
from testsdk import (
    CODE_CREDENTIAL_INVALID,
    CODE_SCOPE_DENIED,
    EVENT_ID_HEADER,
    OPENAPI_PREFIX,
    SIGNATURE_HEADER,
    HttpClient,
    OpenAPICredential,
    OpenAPIManagementClient,
    OpenAPIRuntimeClient,
    Redactor,
    SdkApiError,
    SDKConfig,
    StateTracker,
    TestContext,
    TestRun,
    TraceRecorder,
    WebhookReceiver,
    hash_webhook_secret,
    sign_webhook_payload,
    verify_webhook_signature,
    verify_webhook_signature_with_hash,
    webhook_signature_header,
)
from testsdk.redact import REDACTED, redact_string

# Cross-language vector produced by app/shared/openapiwebhook (Go):
#   hash = HashSecret("plaintext-secret")
#   sig  = SignaturePrefix + Sign(hash, body)
GO_SECRET = "plaintext-secret"
GO_BODY = b'{"event_id":"message.created:1"}'
GO_SECRET_HASH = "600efdbf184d5b284575816b955e4303dcfe1000cbf3d2e9a5fd2b80910770c9"
GO_SIGNATURE = (
    "sha256=ab41571b28814eb34b697d4d51c27684e1054a5f502b2412039c76551de3690d"
)

CREDENTIAL = "aim_oa_" + "a" * 64


def _envelope(body):
    return {"code": 0, "msg": "ok", "body": body}


class _Recorder:
    """Minimal recorder/state/redactor triple for client level tests."""

    def __init__(self):
        self.redactor = Redactor()
        self.state = StateTracker()
        self.recorder = TraceRecorder(self.redactor, self.state)


def _client(base_url, recorder, token=None, headers=None):
    return HttpClient(
        base_url,
        recorder=recorder.recorder,
        state=recorder.state,
        redactor=recorder.redactor,
        token=token,
        headers=headers,
        timeout=5.0,
    )


class OpenAPICredentialTests(unittest.TestCase):
    def test_auth_header_uses_openapi_scheme(self):
        credential = OpenAPICredential(secret=CREDENTIAL, credential_id="42", app_id="7")
        self.assertEqual(
            credential.auth_header(), {"Authorization": f"OpenAPI {CREDENTIAL}"}
        )
        self.assertEqual(OpenAPICredential().auth_header(), {})

    def test_repr_and_str_hide_secret(self):
        credential = OpenAPICredential(secret=CREDENTIAL, credential_id="42")
        self.assertNotIn(CREDENTIAL, str(credential))
        self.assertNotIn(CREDENTIAL, repr(credential))

    def test_config_exposes_openapi_url(self):
        self.assertEqual(SDKConfig().openapi_url, "http://127.0.0.1:8890")
        config = SDKConfig.from_env()
        self.assertTrue(config.openapi_url)


class OpenAPIRedactionTests(unittest.TestCase):
    def test_openapi_scheme_and_credential_patterns(self):
        self.assertEqual(
            redact_string(f"Authorization: OpenAPI {CREDENTIAL}"),
            f"Authorization: OpenAPI {REDACTED}",
        )
        self.assertEqual(
            redact_string(f"cred {CREDENTIAL} end"), f"cred {REDACTED} end"
        )
        # short lookalikes must not be masked
        self.assertEqual(redact_string("aim_oa_short"), "aim_oa_short")

    def test_curl_uses_placeholder_and_records_are_redacted(self):
        captured = {}

        def me(request):
            captured["headers"] = request["headers"]
            return 200, {}, _envelope({"app": {"app_id": "7"}})

        recorder = _Recorder()
        with LocalHttpServer({("GET", f"{OPENAPI_PREFIX}/me"): me}) as server:
            client = _client(
                server.base_url, recorder, token=OpenAPICredential(secret=CREDENTIAL)
            )
            response = client.get(f"{OPENAPI_PREFIX}/me")

        self.assertEqual(captured["headers"]["authorization"], f"OpenAPI {CREDENTIAL}")
        self.assertIn("OpenAPI $AIM_OPENAPI_CREDENTIAL", response.curl)
        self.assertNotIn(CREDENTIAL, response.curl)
        record = response.step
        self.assertNotIn(CREDENTIAL, json.dumps(record, ensure_ascii=False))

    def test_redactor_masks_credential_seen_in_response(self):
        recorder = _Recorder()

        def issue(request):
            return 200, {}, _envelope(
                {
                    "credential": {"credential_id": "9"},
                    "plaintext_secret": CREDENTIAL,
                }
            )

        with LocalHttpServer(
            {("POST", f"{OPENAPI_PREFIX}/apps/7/credentials"): issue}
        ) as server:
            mgmt = OpenAPIManagementClient(_client(server.base_url, recorder))
            view, credential = mgmt.issue_credential("7", name="unit")

        self.assertEqual(view["credential_id"], "9")
        self.assertEqual(credential.secret, CREDENTIAL)
        dumped = json.dumps(recorder.recorder.records, ensure_ascii=False)
        self.assertNotIn(CREDENTIAL, dumped)


class OpenAPIManagementClientTests(unittest.TestCase):
    def setUp(self):
        self.recorder = _Recorder()
        self.requests = []

        def record(request):
            self.requests.append(request)
            return 200, {}, _envelope({"ok": True})

        self.routes = {}
        for method, path in (
            ("POST", "/apps"),
            ("GET", "/apps"),
            ("GET", "/apps/7"),
            ("PUT", "/apps/7"),
            ("DELETE", "/apps/7"),
            ("POST", "/apps/7/enable"),
            ("POST", "/apps/7/disable"),
            ("POST", "/apps/7/credentials"),
            ("GET", "/apps/7/credentials"),
            ("POST", "/apps/7/credentials/9/rotate"),
            ("DELETE", "/apps/7/credentials/9"),
            ("POST", "/apps/7/installations"),
            ("GET", "/apps/7/installations"),
            ("DELETE", "/apps/7/installations/55"),
            ("POST", "/apps/7/direct-conversation"),
            ("GET", "/apps/7/policies"),
            ("PUT", "/apps/7/policies"),
            ("GET", "/apps/7/webhook"),
            ("PUT", "/apps/7/webhook"),
            ("DELETE", "/apps/7/webhook"),
        ):
            self.routes[(method, f"{OPENAPI_PREFIX}{path}")] = record

    def _mgmt(self, server):
        return OpenAPIManagementClient(_client(server.base_url, self.recorder))

    def test_paths_methods_and_bodies(self):
        with LocalHttpServer(self.routes) as server:
            mgmt = self._mgmt(server)
            mgmt.create_app("svc", kind="bot", nickname="nick", description="d")
            mgmt.list_apps()
            mgmt.get_app("7")
            mgmt.update_app("7", name="new", nickname="n2")
            mgmt.delete_app("7")
            mgmt.enable_app("7")
            mgmt.disable_app("7")
            mgmt.create_credential("7", name="c", scopes=["message.send"])
            mgmt.list_credentials("7")
            mgmt.rotate_credential("7", "9")
            mgmt.revoke_credential("7", "9")
            mgmt.install_app("7", 55)
            mgmt.list_installations("7")
            mgmt.uninstall_app("7", 55)
            mgmt.create_direct_conversation("7")
            mgmt.get_policies("7")
            mgmt.set_policies("7", [{"resource": "conversation", "action": "message.send", "effect": "allow"}])
            mgmt.get_webhook("7")
            mgmt.set_webhook("7", "http://127.0.0.1:1/hook", events=["message.created"], rotate_secret=True)
            mgmt.delete_webhook("7")

        seen = [(item["method"], item["path"]) for item in self.requests]
        self.assertEqual(len(seen), 20)
        self.assertEqual(seen[0], ("POST", f"{OPENAPI_PREFIX}/apps"))
        self.assertEqual(
            self.requests[0]["json"],
            {"kind": "bot", "name": "svc", "nickname": "nick", "description": "d"},
        )
        self.assertEqual(
            self.requests[7]["json"], {"name": "c", "scopes": ["message.send"]}
        )
        self.assertEqual(self.requests[11]["json"], {"conversation_id": "55"})
        self.assertEqual(
            self.requests[18]["json"],
            {
                "url": "http://127.0.0.1:1/hook",
                "events": ["message.created"],
                "rotate_secret": True,
            },
        )

    def test_issue_credential_raises_on_error_envelope(self):
        def denied(request):
            return 403, {}, {"code": CODE_SCOPE_DENIED, "msg": "denied", "body": {}}

        with LocalHttpServer(
            {("POST", f"{OPENAPI_PREFIX}/apps/7/credentials"): denied}
        ) as server:
            mgmt = self._mgmt(server)
            with self.assertRaises(SdkApiError) as ctx:
                mgmt.issue_credential("7")
        self.assertEqual(ctx.exception.code, CODE_SCOPE_DENIED)
        self.assertEqual(ctx.exception.status_code, 403)


class OpenAPIRuntimeClientTests(unittest.TestCase):
    def setUp(self):
        self.recorder = _Recorder()
        self.requests = []

        def record(request):
            self.requests.append(request)
            return 200, {}, _envelope({"ok": True})

        self.routes = {
            (method, f"{OPENAPI_PREFIX}{path}"): record
            for method, path in (
                ("GET", "/me"),
                ("GET", "/conversations"),
                ("GET", "/conversations/55/history"),
                ("GET", "/conversations/55/messages"),
                ("GET", "/conversations/55/members"),
                ("POST", "/conversations/55/read-receipt"),
                ("GET", "/conversations/55/read-states"),
                ("POST", "/messages"),
                ("GET", "/attachments/77/download"),
                ("GET", "/webhook"),
                ("PUT", "/webhook"),
                ("DELETE", "/webhook"),
            )
        }

    def _runtime(self, server):
        return OpenAPIRuntimeClient(
            _client(server.base_url, self.recorder, token=OpenAPICredential(secret=CREDENTIAL))
        )

    def test_paths_methods_and_bodies(self):
        with LocalHttpServer(self.routes) as server:
            runtime = self._runtime(server)
            runtime.get_me()
            runtime.list_conversations()
            runtime.get_history(55, limit=10, cursor_created_at=123, cursor_id="9")
            runtime.get_messages(55, direction="forward", cursor_id="9", limit=20)
            runtime.get_members(55)
            runtime.mark_read(55, 999)
            runtime.list_read_states(55)
            runtime.send_message(55, "hello", client_msg_id="cid-1", mentions=["3"])
            runtime.download_attachment("77")
            runtime.get_webhook()
            runtime.set_webhook("http://127.0.0.1:1/hook", enabled=False)
            runtime.delete_webhook()

        self.assertEqual(len(self.requests), 12)
        history = self.requests[2]
        self.assertEqual(history["query"].get("limit"), ["10"])
        self.assertEqual(history["query"].get("cursor_created_at"), ["123"])
        self.assertEqual(history["query"].get("cursor_id"), ["9"])
        messages = self.requests[3]
        self.assertEqual(messages["query"].get("cursor_id"), ["9"])
        self.assertEqual(messages["query"].get("direction"), ["forward"])
        self.assertEqual(messages["query"].get("limit"), ["20"])
        self.assertEqual(
            self.requests[5]["json"], {"last_read_message_id": "999"}
        )
        self.assertEqual(
            self.requests[7]["json"],
            {
                "conversation_id": "55",
                "message_type": "text",
                "content": "hello",
                "client_msg_id": "cid-1",
                "mentions": ["3"],
            },
        )
        self.assertEqual(
            self.requests[10]["json"],
            {"url": "http://127.0.0.1:1/hook", "enabled": False},
        )

    def test_send_message_generates_client_msg_id(self):
        with LocalHttpServer(self.routes) as server:
            self._runtime(server).send_message(55, "hi")
        body = self.requests[0]["json"]
        self.assertTrue(body["client_msg_id"])
        self.assertEqual(body["conversation_id"], "55")

    def test_missing_credential_header_is_not_added(self):
        with LocalHttpServer(self.routes) as server:
            runtime = OpenAPIRuntimeClient(_client(server.base_url, self.recorder))
            runtime.get_me()
        self.assertNotIn("authorization", self.requests[0]["headers"])

    def test_unauthorized_envelope_is_reported(self):
        def unauthorized(request):
            return 401, {}, {"code": CODE_CREDENTIAL_INVALID, "msg": "bad", "body": {}}

        with LocalHttpServer({("GET", f"{OPENAPI_PREFIX}/me"): unauthorized}) as server:
            response = self._runtime(server).get_me()
        self.assertFalse(response.is_api_ok())
        self.assertEqual(response.api_code, CODE_CREDENTIAL_INVALID)
        self.assertEqual(response.status_code, 401)


class WebhookSignatureTests(unittest.TestCase):
    def test_matches_go_vector(self):
        self.assertEqual(hash_webhook_secret(GO_SECRET), GO_SECRET_HASH)
        self.assertEqual(
            webhook_signature_header(GO_SECRET_HASH, GO_BODY), GO_SIGNATURE
        )
        self.assertTrue(
            verify_webhook_signature_with_hash(GO_SECRET_HASH, GO_BODY, GO_SIGNATURE)
        )
        self.assertTrue(verify_webhook_signature(GO_SECRET, GO_BODY, GO_SIGNATURE))

    def test_rejects_tampering_and_bad_input(self):
        self.assertFalse(verify_webhook_signature(GO_SECRET, b"changed", GO_SIGNATURE))
        self.assertFalse(verify_webhook_signature("wrong", GO_BODY, GO_SIGNATURE))
        self.assertFalse(verify_webhook_signature("", GO_BODY, GO_SIGNATURE))
        self.assertFalse(verify_webhook_signature(GO_SECRET, GO_BODY, "deadbeef"))
        self.assertFalse(
            verify_webhook_signature_with_hash("", GO_BODY, GO_SIGNATURE)
        )
        self.assertEqual(
            sign_webhook_payload(GO_SECRET_HASH, GO_BODY),
            GO_SIGNATURE[len("sha256=") :],
        )


class WebhookReceiverTests(unittest.TestCase):
    def _payload(self, event_id="message.created:1", message_id="1"):
        return {
            "event_id": event_id,
            "type": "message.created",
            "app_id": "7",
            "created_at": 1,
            "conversation_id": "55",
            "cursor": {
                "created_at": 1,
                "message_id": message_id,
            },
        }

    def _post(self, url, secret_hash, payload, event_id="message.created:1"):
        body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        return requests.post(
            url,
            data=body,
            headers={
                "Content-Type": "application/json",
                SIGNATURE_HEADER: webhook_signature_header(secret_hash, body),
                EVENT_ID_HEADER: event_id,
            },
            timeout=5,
        )

    def test_receives_verified_delivery_and_records_step(self):
        recorder = _Recorder()
        receiver = WebhookReceiver(
            host="127.0.0.1", secret=GO_SECRET, recorder=recorder.recorder
        )
        with receiver:
            response = self._post(receiver.url, receiver.secret_hash, self._payload())
            self.assertEqual(response.status_code, 200)
            delivery = receiver.wait_for(timeout=5.0)

        self.assertTrue(delivery.verified)
        self.assertEqual(delivery.event_id, "message.created:1")
        self.assertEqual(delivery.type, "message.created")
        self.assertEqual(delivery.conversation_id, "55")
        self.assertEqual(delivery.cursor_id, "1")
        self.assertEqual(delivery.cursor_created_at, 1)
        self.assertTrue(
            verify_webhook_signature(GO_SECRET, delivery.body, delivery.signature)
        )
        kinds = [record["kind"] for record in recorder.recorder.records]
        self.assertIn("webhook", kinds)

    def test_bad_signature_is_flagged(self):
        receiver = WebhookReceiver(host="127.0.0.1", secret=GO_SECRET)
        with receiver:
            self._post(receiver.url, hash_webhook_secret("other"), self._payload())
            delivery = receiver.wait_for(timeout=5.0)
        self.assertFalse(delivery.verified)

    def test_wait_for_predicate_and_timeout(self):
        receiver = WebhookReceiver(host="127.0.0.1", secret=GO_SECRET)
        with receiver:
            self._post(receiver.url, receiver.secret_hash, self._payload(message_id="1"))
            self._post(
                receiver.url,
                receiver.secret_hash,
                self._payload(event_id="message.created:2", message_id="2"),
                event_id="message.created:2",
            )
            delivery = receiver.wait_for(lambda item: item.cursor_id == "2", timeout=5.0)
            self.assertEqual(delivery.event_id, "message.created:2")
            with self.assertRaises(TimeoutError):
                receiver.wait_for(lambda item: item.cursor_id == "missing", timeout=0.3)
            self.assertEqual(len(receiver.snapshot()), 2)
            receiver.clear()
            self.assertEqual(receiver.snapshot(), [])

    def test_url_for_container_gateway(self):
        receiver = WebhookReceiver(host="0.0.0.0", port=0, path="hook")
        with receiver:
            self.assertEqual(
                receiver.url_for("172.22.0.1"),
                f"http://172.22.0.1:{receiver.port}/hook",
            )


class TestContextOpenAPITests(unittest.TestCase):
    def test_context_helpers_wire_clients(self):
        import tempfile

        with tempfile.TemporaryDirectory() as tmp:
            with TestRun(name="openapi-unit", artifacts_root=tmp, verbose=False) as run:
                with TestContext(run) as ctx:
                    self.assertEqual(ctx.openapi_url, run.config.openapi_url)
                    mgmt = ctx.openapi_management(token="jwt-token")
                    runtime = ctx.openapi_runtime(OpenAPICredential(secret=CREDENTIAL))
                    self.assertIsInstance(mgmt, OpenAPIManagementClient)
                    self.assertIsInstance(runtime, OpenAPIRuntimeClient)
                    self.assertEqual(mgmt.http.base_url, run.config.openapi_url)
                    self.assertEqual(
                        runtime.http._merge_headers(None)["Authorization"],
                        f"OpenAPI {CREDENTIAL}",
                    )
                    receiver = ctx.webhook_receiver(host="127.0.0.1", secret=GO_SECRET)
                    receiver.start()
                    self.assertTrue(receiver.port > 0)
                    self.assertEqual(len(ctx._webhook_receivers), 1)
                # close() must stop receivers
                self.assertIsNone(receiver._server)

    def test_webhook_receiver_records_into_run(self):
        import tempfile

        with tempfile.TemporaryDirectory() as tmp:
            with TestRun(name="openapi-webhook", artifacts_root=tmp, verbose=False) as run:
                with TestContext(run) as ctx:
                    receiver = ctx.webhook_receiver(host="127.0.0.1", secret=GO_SECRET)
                    with receiver:
                        body = json.dumps(
                            {
                                "event_id": "message.created:9",
                                "type": "message.created",
                                "conversation_id": "1",
                                "cursor": {"created_at": 1, "message_id": "9"},
                            }
                        ).encode("utf-8")
                        requests.post(
                            receiver.url,
                            data=body,
                            headers={
                                SIGNATURE_HEADER: webhook_signature_header(
                                    receiver.secret_hash, body
                                ),
                                EVENT_ID_HEADER: "message.created:9",
                            },
                            timeout=5,
                        )
                        delivery = receiver.wait_for(timeout=5.0)
                        self.assertTrue(delivery.verified)
                        records = [
                            record
                            for record in run.recorder.records
                            if record["kind"] == "webhook"
                        ]
                        self.assertEqual(len(records), 1)
                        self.assertEqual(records[0]["method"], "WEBHOOK_RECV")


if __name__ == "__main__":
    unittest.main()
