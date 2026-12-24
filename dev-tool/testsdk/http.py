from __future__ import annotations

import json as jsonlib
import shlex
import time
from dataclasses import dataclass, field
from typing import Any, Mapping
from urllib.parse import urlencode

import requests

from .auth import auth_headers
from .redact import REDACTED, Redactor, is_sensitive_key, redact_string
from .state import StateTracker
from .trace import TraceRecorder, extract_trace_id
from .tracing import (
    TraceContext,
    apply_trace_headers,
    trace_context_from_headers,
)


@dataclass
class ApiResponse:
    method: str
    url: str
    status_code: int | None
    headers: dict[str, Any]
    body: Any
    raw_text: str
    elapsed_ms: float
    step: dict[str, Any] = field(default_factory=dict)
    error: str | None = None

    @property
    def step_id(self) -> int | None:
        return self.step.get("seq")

    @property
    def trace_id(self) -> str | None:
        return self.step.get("trace_id")

    @property
    def curl(self) -> str:
        return self.step.get("curl", "")

    @property
    def ok(self) -> bool:
        return self.status_code is not None and 200 <= self.status_code < 300

    @property
    def api_code(self) -> Any:
        if isinstance(self.body, Mapping) and "code" in self.body:
            return self.body.get("code")
        return None

    @property
    def api_message(self) -> Any:
        if isinstance(self.body, Mapping):
            return self.body.get("msg")
        return None

    @property
    def data(self) -> Any:
        if isinstance(self.body, Mapping) and "body" in self.body:
            return self.body.get("body")
        return self.body

    def is_api_ok(self) -> bool:
        return self.ok and self.api_code == 0

    def header(self, name: str, default: Any = None) -> Any:
        lowered = {
            str(key).lower(): value for key, value in (self.headers or {}).items()
        }
        return lowered.get(name.lower(), default)

    def json(self) -> Any:
        return self.body


def _placeholder_header_value(name: str, value: Any, redactor: Redactor) -> str:
    text = str(value)
    if is_sensitive_key(name):
        lowered_name = name.lower()
        if lowered_name == "authorization":
            scheme = text.split(" ", 1)[0] if text else ""
            if scheme.lower() == "bearer":
                return "Bearer $AIM_ACCESS_TOKEN"
            if scheme.lower() == "bot":
                return "Bot $AIM_BOT_TOKEN"
            if scheme.lower() == "openapi":
                return "OpenAPI $AIM_OPENAPI_CREDENTIAL"
            if scheme.lower() == "basic":
                return "Basic $AIM_BASIC_AUTH"
        if "cookie" in lowered_name:
            return "$AIM_COOKIE"
        return REDACTED
    return redactor.redact_headers({name: value}).get(name, "")


def build_curl(
    method: str,
    url: str,
    headers: Mapping[str, Any] | None,
    body: Any,
    *,
    redactor: Redactor,
    body_is_json: bool = False,
) -> str:
    parts = ["curl", "-X", str(method or "GET").upper(), shlex.quote(redactor.url(url))]
    for name, value in (headers or {}).items():
        if str(name).lower() in ("content-length", "accept-encoding", "connection"):
            continue
        placeholder = _placeholder_header_value(str(name), value, redactor)
        parts.extend(["-H", shlex.quote(f"{name}: {placeholder}")])
    if body is not None:
        if body_is_json:
            masked_body = redactor.redact(body)
            rendered = jsonlib.dumps(
                masked_body, ensure_ascii=False, separators=(",", ":")
            )
        elif isinstance(body, (bytes, bytearray)):
            rendered = redact_string(bytes(body).decode("utf-8", errors="replace"))
        elif isinstance(body, Mapping):
            rendered = urlencode(redactor.redact(body))
        else:
            rendered = redact_string(str(body))
        parts.extend(["--data-raw", shlex.quote(rendered)])
    return " ".join(parts)


class HttpClient:
    """HTTP primitive with automatic evidence tracing and redaction."""

    def __init__(
        self,
        base_url: str = "http://127.0.0.1:8888",
        *,
        recorder: TraceRecorder | None = None,
        state: StateTracker | None = None,
        redactor: Redactor | None = None,
        token: Any = None,
        headers: Mapping[str, Any] | None = None,
        timeout: float = 15.0,
        session: requests.Session | None = None,
        name: str = "",
        propagate_trace: bool = True,
        trace_context: TraceContext | None = None,
        capture: bool = True,
    ):
        self.base_url = str(base_url).rstrip("/")
        self.recorder = recorder or TraceRecorder()
        self.state = state if state is not None else self.recorder.state
        self.redactor = redactor if redactor is not None else self.recorder.redactor
        self.token = token
        self.headers: dict[str, Any] = dict(headers or {})
        self.timeout = timeout
        self.session = session or requests.Session()
        self.name = name
        self.propagate_trace = propagate_trace
        self.trace_context = trace_context
        self.capture = capture

    def set_token(self, token: Any) -> None:
        self.token = token

    def _full_url(self, path: str) -> str:
        if str(path).startswith(("http://", "https://")):
            return str(path)
        if not str(path).startswith("/"):
            path = "/" + str(path)
        return f"{self.base_url}{path}"

    def _merge_headers(self, extra: Mapping[str, Any] | None) -> dict[str, Any]:
        merged: dict[str, Any] = {}
        merged.update(self.headers)
        merged.update(auth_headers(self.token))
        if extra:
            merged.update(dict(extra))
        return merged
        return merged

    def _request_lightweight(
        self,
        method_upper: str,
        url: str,
        *,
        json: Any = None,
        data: Any = None,
        headers: Mapping[str, Any] | None = None,
        timeout: float | None = None,
    ) -> ApiResponse:
        started = time.perf_counter()
        response = self.session.request(
            method_upper,
            url,
            json=json,
            data=data,
            headers=dict(headers or {}),
            timeout=timeout if timeout is not None else self.timeout,
        )
        elapsed_ms = (time.perf_counter() - started) * 1000.0
        raw_text = response.text or ""
        try:
            body = response.json() if raw_text.strip() else {}
        except ValueError:
            body = raw_text
        headers_dict = dict(response.headers)
        return ApiResponse(
            method=method_upper,
            url=getattr(response, "url", None) or url,
            status_code=int(response.status_code),
            headers=headers_dict,
            body=body,
            raw_text=raw_text,
            elapsed_ms=elapsed_ms,
            step={},
        )

    def request(
        self,
        method: str,
        path: str,
        *,
        json: Any = None,
        data: Any = None,
        params: Mapping[str, Any] | None = None,
        headers: Mapping[str, Any] | None = None,
        timeout: float | None = None,
        label: str | None = None,
        propagate_trace: bool | None = None,
    ) -> ApiResponse:
        method_upper = str(method or "GET").upper()
        url = self._full_url(path)
        if params:
            separator = "&" if "?" in url else "?"
            url = f"{url}{separator}{urlencode(params, doseq=True)}"
        merged_headers = self._merge_headers(headers)
        if not self.capture:
            return self._request_lightweight(
                method_upper,
                url,
                json=json,
                data=data,
                headers=merged_headers,
                timeout=timeout,
            )
        enable_trace = (
            self.propagate_trace if propagate_trace is None else propagate_trace
        )
        request_trace: TraceContext | None = None
        if enable_trace:
            base_context = self.trace_context or self.recorder.current_trace_context()
            if base_context is not None:
                merged_headers, request_trace = apply_trace_headers(
                    merged_headers, base_context
                )
            else:
                request_trace = trace_context_from_headers(merged_headers)
        else:
            request_trace = trace_context_from_headers(merged_headers)
        request_trace_id = request_trace.trace_id if request_trace else None
        request_body_label = json if json is not None else data
        self.redactor.add_secrets_from(merged_headers)
        self.redactor.add_secrets_from(request_body_label)
        self.redactor.add_url_secrets(url)
        request_summary = {
            "headers": merged_headers,
            "body": request_body_label,
        }
        curl = build_curl(
            method_upper,
            url,
            merged_headers,
            request_body_label,
            redactor=self.redactor,
            body_is_json=json is not None,
        )
        before = self.state.snapshot()
        started = time.perf_counter()
        try:
            response = self.session.request(
                method_upper,
                url,
                json=json,
                data=data,
                headers=merged_headers,
                timeout=timeout if timeout is not None else self.timeout,
            )
        except Exception as exc:
            elapsed_ms = (time.perf_counter() - started) * 1000.0
            error_text = f"{type(exc).__name__}: {exc}"
            step = self.recorder.record_http(
                method=method_upper,
                url=url,
                status=None,
                duration_ms=elapsed_ms,
                request_summary=request_summary,
                response_summary=None,
                trace_id=request_trace_id,
                state_diff=self.state.diff(before),
                ok=False,
                error=error_text,
                name=label
                or f"{self.name} {method_upper} {self.redactor.url(url)}".strip(),
                curl=curl,
            )
            try:
                exc.sdk_step = step  # type: ignore[attr-defined]
                exc.sdk_curl = curl  # type: ignore[attr-defined]
            except Exception:
                pass
            raise
        elapsed_ms = (time.perf_counter() - started) * 1000.0
        raw_text = response.text or ""
        try:
            body = response.json() if raw_text.strip() else {}
        except ValueError:
            body = raw_text
        response_headers = dict(response.headers)
        self.redactor.add_secrets_from(response_headers)
        self.redactor.add_secrets_from(body)
        response_trace = trace_context_from_headers(response_headers)
        trace_id = (
            response_trace.trace_id
            if response_trace is not None
            else (extract_trace_id(response_headers) or request_trace_id)
        )
        actual_url = getattr(response, "url", None) or url
        response_summary = {"headers": response_headers, "body": body}
        status_code = int(response.status_code)
        ok = 200 <= status_code < 300
        step = self.recorder.record_http(
            method=method_upper,
            url=actual_url,
            status=status_code,
            duration_ms=elapsed_ms,
            request_summary=request_summary,
            response_summary=response_summary,
            trace_id=trace_id,
            state_diff=self.state.diff(before),
            ok=ok,
            name=label
            or f"{self.name} {method_upper} {self.redactor.url(actual_url)}".strip(),
            curl=curl,
        )
        return ApiResponse(
            method=method_upper,
            url=actual_url,
            status_code=status_code,
            headers=response_headers,
            body=body,
            raw_text=raw_text,
            elapsed_ms=elapsed_ms,
            step=step,
        )

    def get(self, path: str, **kwargs: Any) -> ApiResponse:
        return self.request("GET", path, **kwargs)

    def post(self, path: str, **kwargs: Any) -> ApiResponse:
        return self.request("POST", path, **kwargs)

    def put(self, path: str, **kwargs: Any) -> ApiResponse:
        return self.request("PUT", path, **kwargs)

    def patch(self, path: str, **kwargs: Any) -> ApiResponse:
        return self.request("PATCH", path, **kwargs)

    def delete(self, path: str, **kwargs: Any) -> ApiResponse:
        return self.request("DELETE", path, **kwargs)

    def close(self) -> None:
        self.session.close()

    def __enter__(self) -> "HttpClient":
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        self.close()
        return False
