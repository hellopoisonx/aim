from __future__ import annotations

import contextvars
import json
import threading
import time
from datetime import datetime, timezone
from typing import Any, Callable, Mapping

from .redact import Redactor
from .state import StateTracker
from .tracing import TraceContext, current_trace_context

_CURRENT_CASE: contextvars.ContextVar[str] = contextvars.ContextVar(
    "testsdk_current_case", default=""
)


def utc_now() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds")


def get_current_case() -> str:
    return _CURRENT_CASE.get()


def set_current_case(name: str) -> contextvars.Token:
    return _CURRENT_CASE.set(name or "")


def reset_current_case(token: contextvars.Token) -> None:
    _CURRENT_CASE.reset(token)


def extract_trace_id(headers: Mapping[str, Any] | None) -> str | None:
    if not headers:
        return None
    lowered = {str(key).lower(): value for key, value in headers.items()}
    for key in ("x-trace-id", "trace-id", "x-request-id", "request-id", "x-b3-traceid"):
        value = lowered.get(key)
        if value:
            return str(value).strip() or None
    traceparent = lowered.get("traceparent")
    if traceparent:
        parts = str(traceparent).strip().split("-")
        if len(parts) >= 4 and len(parts[1]) == 32:
            return parts[1]
        return str(traceparent).strip() or None
    return None


class TraceRecorder:
    """Thread-safe step recorder producing the trace.jsonl schema."""

    def __init__(
        self,
        redactor: Redactor | None = None,
        state: StateTracker | None = None,
        sink: Callable[[dict[str, Any]], None] | None = None,
    ):
        self.redactor = redactor or Redactor()
        self.state = state if state is not None else StateTracker()
        self.sink = sink
        self.records: list[dict[str, Any]] = []
        self._seq = 0
        self._lock = threading.RLock()
        self.default_trace_context: TraceContext | None = None

    @property
    def current_seq(self) -> int:
        with self._lock:
            return self._seq

    @property
    def current_case(self) -> str:
        return get_current_case()

    def current_trace_context(self) -> TraceContext | None:
        return current_trace_context() or self.default_trace_context

    def record(
        self,
        *,
        kind: str = "step",
        name: str = "",
        method: str = "",
        url: str = "",
        status: Any = None,
        duration_ms: float | None = None,
        request_summary: Any = None,
        response_summary: Any = None,
        trace_id: str | None = None,
        state_diff: Any = None,
        ok: bool = True,
        error: str | None = None,
        case: str | None = None,
        **extra: Any,
    ) -> dict[str, Any]:
        with self._lock:
            self._seq += 1
            record: dict[str, Any] = {
                "seq": self._seq,
                "ts": utc_now(),
                "case": case if case is not None else self.current_case,
                "kind": kind,
                "name": self.redactor.redact(name or ""),
                "method": str(method or "").upper(),
                "url": self.redactor.url(str(url or "")),
                "status": status,
                "duration_ms": round(float(duration_ms), 3)
                if duration_ms is not None
                else None,
                "request_summary": self.redactor.redact(request_summary)
                if request_summary is not None
                else None,
                "response_summary": self.redactor.redact(response_summary)
                if response_summary is not None
                else None,
                "trace_id": trace_id or None,
                "state_diff": self.redactor.redact(state_diff)
                if state_diff is not None
                else {},
                "ok": bool(ok),
                "error": self.redactor.redact(error) if error is not None else None,
            }
            for key, value in extra.items():
                if key in record:
                    continue
                record[key] = self.redactor.redact(value)
            self.records.append(record)
            if self.sink is not None:
                self.sink(record)
            return record

    def record_http(
        self,
        *,
        method: str,
        url: str,
        status: Any,
        duration_ms: float,
        request_summary: Any,
        response_summary: Any,
        trace_id: str | None,
        state_diff: Any,
        ok: bool,
        error: str | None = None,
        name: str = "",
        curl: str = "",
    ) -> dict[str, Any]:
        return self.record(
            kind="http",
            name=name or f"{method.upper()} {url}",
            method=method,
            url=url,
            status=status,
            duration_ms=duration_ms,
            request_summary=request_summary,
            response_summary=response_summary,
            trace_id=trace_id,
            state_diff=state_diff,
            ok=ok,
            error=error,
            curl=curl,
        )

    def record_ws(
        self,
        *,
        direction: str,
        url: str,
        frame_type: str,
        frame_seq: int | None,
        payload: Any,
        duration_ms: float | None = None,
        status: Any = None,
        error: str | None = None,
        ok: bool = True,
        name: str = "",
        state_diff: Any = None,
        trace_id: str | None = None,
        response_headers: Mapping[str, Any] | None = None,
        frame_trace: Mapping[str, Any] | None = None,
    ) -> dict[str, Any]:
        summary: dict[str, Any] = {
            "frame_type": frame_type,
            "seq": frame_seq,
            "payload": payload,
        }
        if frame_trace:
            summary.update(dict(frame_trace))
        if direction == "recv":
            request_summary = None
            response_summary = summary
            method = "WS_RECV"
        elif direction == "connect":
            request_summary = {"headers": payload or {}}
            response_summary = {
                "connected": ok,
                "headers": dict(response_headers or {}),
            }
            method = "WS_CONNECT"
        else:
            request_summary = summary
            response_summary = None
            method = "WS_SEND"
        return self.record(
            kind="ws",
            name=name or f"{method} {frame_type}",
            method=method,
            url=url,
            status=status,
            duration_ms=duration_ms,
            request_summary=request_summary,
            response_summary=response_summary,
            trace_id=trace_id,
            state_diff=state_diff if state_diff is not None else {},
            ok=ok,
            error=error,
            direction=direction,
            frame_type=frame_type,
            frame_seq=frame_seq,
        )

    def record_assert(
        self,
        *,
        name: str,
        passed: bool,
        message: str = "",
        expected: Any = None,
        actual: Any = None,
        evidence: Any = None,
        step_id: int | None = None,
        method: str = "",
        url: str = "",
        curl: str = "",
        trace_id: str | None = None,
        duration_ms: float = 0.0,
    ) -> dict[str, Any]:
        return self.record(
            kind="assert",
            name=name,
            method="ASSERT",
            url=url,
            status=None,
            duration_ms=duration_ms,
            request_summary={
                "assertion": name,
                "expected": expected,
                "actual": actual,
                "evidence": evidence,
            },
            response_summary=None,
            trace_id=trace_id,
            state_diff={},
            ok=passed,
            error=message if not passed else None,
            result="pass" if passed else "fail",
            step_id=step_id,
            assertion_method=method,
            curl=curl,
        )

    def last_call(self) -> dict[str, Any] | None:
        with self._lock:
            for record in reversed(self.records):
                if record.get("kind") in ("http", "ws"):
                    return record
        return None

    def write_jsonl(self, path: str) -> None:
        with self._lock:
            snapshot = list(self.records)
        with open(path, "w", encoding="utf-8") as handle:
            for record in snapshot:
                handle.write(json.dumps(record, ensure_ascii=False, default=str) + "\n")


def measure(func: Callable[[], Any]) -> tuple[Any, float]:
    start = time.perf_counter()
    result = func()
    return result, (time.perf_counter() - start) * 1000.0
