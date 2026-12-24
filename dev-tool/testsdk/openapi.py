"""OpenAPI v2 (``app/openapi/api``) primitives for the test SDK.

The OpenAPI platform is an independent HTTP service (``:8890``) with two
surfaces:

* management — user JWT (``Authorization: Bearer <access token>``) on
  ``/api/openapi/v2/apps*``;
* runtime — application credential (``Authorization: OpenAPI aim_oa_...``) on
  ``/api/openapi/v2/{me,conversations,messages,attachments,webhook}``.

Both surfaces answer with the shared AIM envelope
``{"code":0,"msg":"ok","body":{...}}``, so ``ApiResponse.is_api_ok()`` and the
``Checks`` assertions work unchanged. Every call still goes through
:class:`~testsdk.http.HttpClient`, which keeps evidence, redaction and
``trace.jsonl`` records identical to the gateway suites.

Webhook helpers mirror ``app/shared/openapiwebhook``: the signature is
``HMAC-SHA256(key=sha256(plaintext_secret), raw_body)`` carried in
``X-AIM-Signature: sha256=<hex>`` next to ``X-AIM-Event-ID``.
"""

from __future__ import annotations

import hashlib
import hmac
import json
import threading
import time
import uuid
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Callable, Mapping, Sequence

from .auth import OpenAPICredential
from .errors import ensure_api_ok
from .http import ApiResponse, HttpClient
from .redact import Redactor
from .state import StateTracker
from .trace import TraceRecorder

OPENAPI_PREFIX = "/api/openapi/v2"

# Error codes mirrored from app/shared/errorx (OpenAPI v2 block + shared ones).
CODE_BAD_INPUT = 40000
CODE_FORBIDDEN = 40300
CODE_NOT_FOUND = 40400
CODE_CONFLICT = 40900
CODE_RATE_LIMIT = 42900
CODE_INTERNAL = 50000
CODE_CREDENTIAL_INVALID = 40120
CODE_CREDENTIAL_REVOKED = 40121
CODE_APP_DISABLED = 40122
CODE_SCOPE_DENIED = 40320
CODE_WEBHOOK_INVALID = 40020
CODE_APP_INVALID = 40021
CODE_STATE_CONFLICT = 40920

EVENT_MESSAGE_CREATED = "message.created"
SIGNATURE_PREFIX = "sha256="
SIGNATURE_HEADER = "X-AIM-Signature"
EVENT_ID_HEADER = "X-AIM-Event-ID"

# Runtime scopes accepted by POST /apps/:id/credentials (see service.go).
DEFAULT_RUNTIME_SCOPES: tuple[str, ...] = (
    "conversation.list",
    "conversation.history",
    "conversation.members",
    "message.send",
    "receipt.read",
    "receipt.write",
    "attachment.download",
    "webhook.manage",
    "webhook.subscribe",
)


def _url(prefix: str, suffix: str) -> str:
    return f"{prefix.rstrip('/')}{suffix}"




class OpenAPIManagementClient:
    """Management surface (``Authorization: Bearer <user access token>``).

    Every method returns the raw :class:`ApiResponse` so assertions can be made
    against evidence; use :meth:`issue_credential` when the plaintext secret is
    required (it raises :class:`~testsdk.errors.SdkApiError` on failure).
    """

    def __init__(self, http: HttpClient, *, prefix: str = OPENAPI_PREFIX):
        self.http = http
        self.prefix = prefix.rstrip("/")

    # ── apps ────────────────────────────────────────────────────────────
    def create_app(
        self,
        name: str,
        *,
        kind: str = "service",
        nickname: str = "",
        avatar: str = "",
        description: str = "",
    ) -> ApiResponse:
        body: dict[str, Any] = {"kind": kind, "name": name}
        if nickname:
            body["nickname"] = nickname
        if avatar:
            body["avatar"] = avatar
        if description:
            body["description"] = description
        return self.http.post(_url(self.prefix, "/apps"), json=body)

    def list_apps(self) -> ApiResponse:
        return self.http.get(_url(self.prefix, "/apps"))

    def get_app(self, app_id: str) -> ApiResponse:
        return self.http.get(_url(self.prefix, f"/apps/{app_id}"))

    def update_app(
        self,
        app_id: str,
        *,
        name: str,
        nickname: str = "",
        avatar: str = "",
        description: str = "",
    ) -> ApiResponse:
        body: dict[str, Any] = {"name": name}
        if nickname:
            body["nickname"] = nickname
        if avatar:
            body["avatar"] = avatar
        if description:
            body["description"] = description
        return self.http.put(_url(self.prefix, f"/apps/{app_id}"), json=body)

    def delete_app(self, app_id: str) -> ApiResponse:
        return self.http.delete(_url(self.prefix, f"/apps/{app_id}"))

    def enable_app(self, app_id: str) -> ApiResponse:
        return self.http.post(_url(self.prefix, f"/apps/{app_id}/enable"))

    def disable_app(self, app_id: str) -> ApiResponse:
        return self.http.post(_url(self.prefix, f"/apps/{app_id}/disable"))

    # ── credentials ────────────────────────────────────────────────────
    def create_credential(
        self,
        app_id: str,
        *,
        name: str = "",
        scopes: Sequence[str] | None = None,
        expires_at: int = 0,
    ) -> ApiResponse:
        body: dict[str, Any] = {}
        if name:
            body["name"] = name
        if scopes is not None:
            body["scopes"] = list(scopes)
        if expires_at:
            body["expires_at"] = int(expires_at)
        return self.http.post(
            _url(self.prefix, f"/apps/{app_id}/credentials"), json=body
        )

    def issue_credential(
        self,
        app_id: str,
        *,
        name: str = "",
        scopes: Sequence[str] | None = None,
        expires_at: int = 0,
    ) -> tuple[dict[str, Any], OpenAPICredential]:
        """Create a credential and return ``(credential_view, credential)``.

        The plaintext secret is only returned once by the server; it is kept in
        an :class:`OpenAPICredential` so it never lands in ``repr`` output and is
        registered with the redactor on the next request.
        """

        response = self.create_credential(
            app_id, name=name, scopes=scopes, expires_at=expires_at
        )
        data = ensure_api_ok(response) or {}
        view = dict(data.get("credential") or {})
        credential = OpenAPICredential(
            secret=str(data.get("plaintext_secret") or ""),
            credential_id=str(view.get("credential_id") or ""),
            app_id=str(view.get("app_id") or app_id),
            scopes=[str(scope) for scope in (view.get("scopes") or [])],
            expires_at=int(view.get("expires_at") or 0),
        )
        return view, credential

    def list_credentials(self, app_id: str) -> ApiResponse:
        return self.http.get(_url(self.prefix, f"/apps/{app_id}/credentials"))

    def rotate_credential(self, app_id: str, credential_id: str) -> ApiResponse:
        return self.http.post(
            _url(self.prefix, f"/apps/{app_id}/credentials/{credential_id}/rotate")
        )

    def revoke_credential(self, app_id: str, credential_id: str) -> ApiResponse:
        return self.http.delete(
            _url(self.prefix, f"/apps/{app_id}/credentials/{credential_id}")
        )

    # ── installations ──────────────────────────────────────────────────
    def install_app(self, app_id: str, conversation_id: str | int) -> ApiResponse:
        return self.http.post(
            _url(self.prefix, f"/apps/{app_id}/installations"),
            json={"conversation_id": str(conversation_id)},
        )

    def list_installations(self, app_id: str) -> ApiResponse:
        return self.http.get(_url(self.prefix, f"/apps/{app_id}/installations"))

    def uninstall_app(self, app_id: str, conversation_id: str | int) -> ApiResponse:
        return self.http.delete(
            _url(
                self.prefix,
                f"/apps/{app_id}/installations/{conversation_id}",
            )
        )

    def create_direct_conversation(self, app_id: str) -> ApiResponse:
        return self.http.post(
            _url(self.prefix, f"/apps/{app_id}/direct-conversation")
        )

    # ── ABAC policies ──────────────────────────────────────────────────
    def get_policies(self, app_id: str) -> ApiResponse:
        return self.http.get(_url(self.prefix, f"/apps/{app_id}/policies"))

    def set_policies(
        self, app_id: str, rules: Sequence[Mapping[str, Any]]
    ) -> ApiResponse:
        return self.http.put(
            _url(self.prefix, f"/apps/{app_id}/policies"),
            json={"rules": [dict(rule) for rule in rules]},
        )

    # ── webhook (management view) ──────────────────────────────────────
    def get_webhook(self, app_id: str) -> ApiResponse:
        return self.http.get(_url(self.prefix, f"/apps/{app_id}/webhook"))

    def set_webhook(
        self,
        app_id: str,
        url: str,
        *,
        events: Sequence[str] | None = None,
        enabled: bool | None = None,
        secret: str = "",
        rotate_secret: bool = False,
    ) -> ApiResponse:
        body = webhook_body(
            url, events=events, enabled=enabled, secret=secret, rotate_secret=rotate_secret
        )
        return self.http.put(_url(self.prefix, f"/apps/{app_id}/webhook"), json=body)

    def delete_webhook(self, app_id: str) -> ApiResponse:
        return self.http.delete(_url(self.prefix, f"/apps/{app_id}/webhook"))


class OpenAPIRuntimeClient:
    """Runtime surface (``Authorization: OpenAPI <credential>``)."""

    def __init__(self, http: HttpClient, *, prefix: str = OPENAPI_PREFIX):
        self.http = http
        self.prefix = prefix.rstrip("/")

    def get_me(self) -> ApiResponse:
        return self.http.get(_url(self.prefix, "/me"))

    def list_conversations(self) -> ApiResponse:
        return self.http.get(_url(self.prefix, "/conversations"))

    def get_history(
        self,
        conversation_id: str | int,
        *,
        limit: int = 50,
        cursor_created_at: int = 0,
        cursor_id: str = "",
    ) -> ApiResponse:
        params: dict[str, Any] = {"limit": int(limit)}
        if cursor_created_at:
            params["cursor_created_at"] = int(cursor_created_at)
        if cursor_id:
            params["cursor_id"] = str(cursor_id)
        return self.http.get(
            _url(self.prefix, f"/conversations/{conversation_id}/history"),
            params=params,
        )

    def get_messages(
        self,
        conversation_id: str | int,
        *,
        direction: str = "backward",
        cursor_id: str = "",
        limit: int = 50,
    ) -> ApiResponse:
        params: dict[str, Any] = {
            "direction": direction,
            "limit": int(limit),
        }
        if cursor_id:
            params["cursor_id"] = str(cursor_id)
        return self.http.get(
            _url(self.prefix, f"/conversations/{conversation_id}/messages"),
            params=params,
        )

    def get_members(self, conversation_id: str | int) -> ApiResponse:
        return self.http.get(
            _url(self.prefix, f"/conversations/{conversation_id}/members")
        )

    def mark_read(
        self, conversation_id: str | int, last_read_message_id: str | int
    ) -> ApiResponse:
        return self.http.post(
            _url(self.prefix, f"/conversations/{conversation_id}/read-receipt"),
            json={"last_read_message_id": str(last_read_message_id)},
        )

    def list_read_states(self, conversation_id: str | int) -> ApiResponse:
        return self.http.get(
            _url(self.prefix, f"/conversations/{conversation_id}/read-states")
        )

    def send_message(
        self,
        conversation_id: str | int,
        content: str,
        *,
        message_type: str = "text",
        client_msg_id: str = "",
        mentions: Sequence[str] | None = None,
    ) -> ApiResponse:
        body: dict[str, Any] = {
            "conversation_id": str(conversation_id),
            "message_type": message_type,
            "content": content,
            "client_msg_id": client_msg_id or new_client_msg_id(),
        }
        if mentions:
            body["mentions"] = [str(item) for item in mentions]
        return self.http.post(_url(self.prefix, "/messages"), json=body)

    def download_attachment(self, file_id: str) -> ApiResponse:
        return self.http.get(_url(self.prefix, f"/attachments/{file_id}/download"))

    def get_webhook(self) -> ApiResponse:
        return self.http.get(_url(self.prefix, "/webhook"))

    def set_webhook(
        self,
        url: str,
        *,
        events: Sequence[str] | None = None,
        enabled: bool | None = None,
        secret: str = "",
        rotate_secret: bool = False,
    ) -> ApiResponse:
        body = webhook_body(
            url, events=events, enabled=enabled, secret=secret, rotate_secret=rotate_secret
        )
        return self.http.put(_url(self.prefix, "/webhook"), json=body)

    def delete_webhook(self) -> ApiResponse:
        return self.http.delete(_url(self.prefix, "/webhook"))


def new_client_msg_id() -> str:
    return str(uuid.uuid4())

def webhook_body(
    url: str,
    *,
    events: Sequence[str] | None = None,
    enabled: bool | None = None,
    secret: str = "",
    rotate_secret: bool = False,
) -> dict[str, Any]:
    body: dict[str, Any] = {"url": url}
    if events is not None:
        body["events"] = list(events)
    if enabled is not None:
        body["enabled"] = bool(enabled)
    if secret:
        body["secret"] = secret
    if rotate_secret:
        body["rotate_secret"] = True
    return body


# ── webhook signature contract (app/shared/openapiwebhook) ──────────────
def hash_webhook_secret(plaintext: str) -> str:
    """``sha256(plaintext)`` hex — the key the server signs with."""

    return hashlib.sha256(str(plaintext).encode("utf-8")).hexdigest()


def sign_webhook_payload(secret_hash: str, body: bytes) -> str:
    """Lowercase hex ``HMAC-SHA256(key=secret_hash, body)``."""

    mac = hmac.new(str(secret_hash).encode("utf-8"), bytes(body), hashlib.sha256)
    return mac.hexdigest()


def webhook_signature_header(secret_hash: str, body: bytes) -> str:
    return f"{SIGNATURE_PREFIX}{sign_webhook_payload(secret_hash, body)}"


def verify_webhook_signature_with_hash(
    secret_hash: str, body: bytes, header: str
) -> bool:
    if not secret_hash or not str(header or "").startswith(SIGNATURE_PREFIX):
        return False
    got = str(header)[len(SIGNATURE_PREFIX) :]
    expected = sign_webhook_payload(secret_hash, body)
    return hmac.compare_digest(got, expected)


def verify_webhook_signature(plaintext_secret: str, body: bytes, header: str) -> bool:
    if not plaintext_secret:
        return False
    return verify_webhook_signature_with_hash(
        hash_webhook_secret(plaintext_secret), body, header
    )


@dataclass
class WebhookDelivery:
    """One received webhook request (raw body kept for signature checks)."""

    path: str = ""
    headers: dict[str, str] = field(default_factory=dict)
    body: bytes = b""
    json: Any = None
    received_at: float = 0.0
    signature: str = ""
    event_id: str = ""
    verified: bool | None = None

    @property
    def type(self) -> str:
        return str((self.json or {}).get("type") or "")

    @property
    def cursor(self) -> dict[str, Any]:
        cursor = (self.json or {}).get("cursor")
        return cursor if isinstance(cursor, dict) else {}

    @property
    def conversation_id(self) -> str:
        return str((self.json or {}).get("conversation_id") or "")

    @property
    def cursor_id(self) -> str:
        return str(self.cursor.get("message_id") or "")

    @property
    def cursor_created_at(self) -> int:
        try:
            return int(self.cursor.get("created_at") or 0)
        except (TypeError, ValueError):
            return 0


class _WebhookHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_POST(self) -> None:  # noqa: N802 - BaseHTTPRequestHandler API
        receiver: WebhookReceiver = self.server.receiver  # type: ignore[attr-defined]
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b""
        headers = {str(key).lower(): str(value) for key, value in self.headers.items()}
        receiver._accept(self.path, headers, raw)  # noqa: SLF001 - internal hook
        payload = receiver.response_body
        data = (
            json.dumps(payload, ensure_ascii=False).encode("utf-8")
            if not isinstance(payload, (bytes, bytearray))
            else bytes(payload)
        )
        self.send_response(receiver.status_code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
        return


class WebhookReceiver:
    """Threaded HTTP receiver for OpenAPI webhook deliveries.

    Deliveries are appended to :attr:`deliveries` and, when a recorder is
    supplied, written into ``trace.jsonl`` as ``WEBHOOK_RECV`` steps so the
    report shows the delivery next to the triggering API call.

    ``url`` is the loopback address for host-side callers; use
    :meth:`url_for` with the docker bridge gateway (for example
    ``172.22.0.1``) when the sender runs inside a container.
    """

    def __init__(
        self,
        *,
        host: str = "0.0.0.0",
        port: int = 0,
        path: str = "/webhook",
        secret: str = "",
        secret_hash: str = "",
        recorder: TraceRecorder | None = None,
        state: StateTracker | None = None,
        redactor: Redactor | None = None,
        status_code: int = 200,
        response_body: Any = None,
    ):
        self.host = host
        self.path = path if path.startswith("/") else f"/{path}"
        self.secret = secret
        self.secret_hash = secret_hash or (hash_webhook_secret(secret) if secret else "")
        self.recorder = recorder
        self.state = state if state is not None else (recorder.state if recorder else None)
        self.redactor = redactor if redactor is not None else (recorder.redactor if recorder else None)
        self.status_code = status_code
        self.response_body = {"ok": True} if response_body is None else response_body
        self.deliveries: list[WebhookDelivery] = []
        self._lock = threading.Lock()
        self._cond = threading.Condition(self._lock)
        self._server: Any = None
        self._thread: threading.Thread | None = None
        self.port = int(port)
        if self.redactor is not None and self.secret:
            self.redactor.add_secret(self.secret)

    # ── lifecycle ──────────────────────────────────────────────────────
    def start(self) -> "WebhookReceiver":
        if self._server is not None:
            return self
        server = ThreadingHTTPServer((self.host, self.port), _WebhookHandler)
        server.receiver = self  # type: ignore[attr-defined]
        self._server = server
        self.port = int(server.server_address[1])
        self._thread = threading.Thread(target=server.serve_forever, daemon=True)
        self._thread.start()
        return self

    def stop(self) -> None:
        if self._server is not None:
            self._server.shutdown()
            self._server.server_close()
            self._server = None
        if self._thread is not None:
            self._thread.join(timeout=2.0)
            self._thread = None

    def __enter__(self) -> "WebhookReceiver":
        return self.start()

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        self.stop()
        return False

    # ── addressing ─────────────────────────────────────────────────────
    @property
    def url(self) -> str:
        return self.url_for("127.0.0.1")

    def url_for(self, host: str) -> str:
        return f"http://{host}:{self.port}{self.path}"

    # ── inspection ─────────────────────────────────────────────────────
    def clear(self) -> None:
        with self._lock:
            self.deliveries.clear()

    def snapshot(self) -> list[WebhookDelivery]:
        with self._lock:
            return list(self.deliveries)

    def wait_for(
        self,
        predicate: Callable[[WebhookDelivery], bool] | None = None,
        *,
        timeout: float = 10.0,
        interval: float = 0.1,
    ) -> WebhookDelivery:
        """Block until a matching delivery arrives; raises ``TimeoutError``."""

        deadline = time.monotonic() + timeout
        seen = 0
        with self._lock:
            while True:
                while seen < len(self.deliveries):
                    delivery = self.deliveries[seen]
                    seen += 1
                    if predicate is None or predicate(delivery):
                        return delivery
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    break
                self._cond.wait(min(interval, remaining))
        raise TimeoutError(
            f"no matching webhook delivery within {timeout}s "
            f"(received {len(self.snapshot())})"
        )

    # ── internals ──────────────────────────────────────────────────────
    def _accept(self, path: str, headers: Mapping[str, str], raw: bytes) -> None:
        try:
            parsed = json.loads(raw.decode("utf-8")) if raw else None
        except ValueError:
            parsed = None
        signature = str(headers.get(SIGNATURE_HEADER.lower()) or "")
        event_id = str(headers.get(EVENT_ID_HEADER.lower()) or "")
        verified: bool | None = None
        if self.secret_hash:
            verified = verify_webhook_signature_with_hash(self.secret_hash, raw, signature)
        delivery = WebhookDelivery(
            path=path,
            headers=dict(headers),
            body=raw,
            json=parsed,
            received_at=time.time(),
            signature=signature,
            event_id=event_id,
            verified=verified,
        )
        with self._cond:
            self.deliveries.append(delivery)
            self._cond.notify_all()
        if self.recorder is not None:
            before = self.state.snapshot() if self.state is not None else {}
            self.recorder.record(
                kind="webhook",
                name=f"WEBHOOK_RECV {event_id or path}",
                method="WEBHOOK_RECV",
                url=f"http://{self.host}:{self.port}{path}",
                status=self.status_code,
                duration_ms=0.0,
                request_summary={
                    "headers": dict(headers),
                    "body": parsed if parsed is not None else raw.decode("utf-8", "replace"),
                },
                response_summary={"status": self.status_code},
                trace_id=None,
                state_diff=self.state.diff(before) if self.state is not None else {},
                ok=bool(verified) if verified is not None else True,
                error=None if verified is not False else "signature verification failed",
                event_id=event_id,
                signature_valid=verified,
            )


def openapi_error_codes() -> dict[str, int]:
    """Named OpenAPI v2 error codes for assertions."""

    return {
        "credential_invalid": CODE_CREDENTIAL_INVALID,
        "credential_revoked": CODE_CREDENTIAL_REVOKED,
        "app_disabled": CODE_APP_DISABLED,
        "scope_denied": CODE_SCOPE_DENIED,
        "webhook_invalid": CODE_WEBHOOK_INVALID,
        "app_invalid": CODE_APP_INVALID,
        "state_conflict": CODE_STATE_CONFLICT,
        "bad_input": CODE_BAD_INPUT,
        "forbidden": CODE_FORBIDDEN,
        "not_found": CODE_NOT_FOUND,
        "conflict": CODE_CONFLICT,
        "rate_limit": CODE_RATE_LIMIT,
        "internal": CODE_INTERNAL,
    }


__all__ = [
    "CODE_APP_DISABLED",
    "CODE_APP_INVALID",
    "CODE_BAD_INPUT",
    "CODE_CONFLICT",
    "CODE_CREDENTIAL_INVALID",
    "CODE_CREDENTIAL_REVOKED",
    "CODE_FORBIDDEN",
    "CODE_INTERNAL",
    "CODE_NOT_FOUND",
    "CODE_RATE_LIMIT",
    "CODE_SCOPE_DENIED",
    "CODE_STATE_CONFLICT",
    "CODE_WEBHOOK_INVALID",
    "DEFAULT_RUNTIME_SCOPES",
    "EVENT_ID_HEADER",
    "EVENT_MESSAGE_CREATED",
    "OPENAPI_PREFIX",
    "SIGNATURE_HEADER",
    "SIGNATURE_PREFIX",
    "OpenAPICredential",
    "OpenAPIManagementClient",
    "OpenAPIRuntimeClient",
    "WebhookDelivery",
    "WebhookReceiver",
    "hash_webhook_secret",
    "new_client_msg_id",
    "openapi_error_codes",
    "sign_webhook_payload",
    "verify_webhook_signature",
    "verify_webhook_signature_with_hash",
    "webhook_body",
    "webhook_signature_header",
]
