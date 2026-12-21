from __future__ import annotations

import contextvars
import re
import secrets
from dataclasses import dataclass
from typing import Any, Mapping

TRACEPARENT_HEADER = "traceparent"
TRACESTATE_HEADER = "tracestate"

_TRACEPARENT_RE = re.compile(
    r"^([0-9a-f]{2})-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})(?:-(.*))?$"
)
_ZERO_TRACE_ID = "0" * 32
_ZERO_SPAN_ID = "0" * 16

_CURRENT_TRACE_CONTEXT: contextvars.ContextVar["TraceContext | None"] = (
    contextvars.ContextVar("testsdk_trace_context", default=None)
)


def _random_hex(length: int, invalid_value: str) -> str:
    while True:
        value = secrets.token_hex(length)
        if value != invalid_value and set(value) != {"0"}:
            return value


def normalize_trace_id(value: Any) -> str | None:
    if value is None:
        return None
    text = str(value).strip().lower()
    if re.fullmatch(r"[0-9a-f]{32}", text) and text != _ZERO_TRACE_ID:
        return text
    return None


@dataclass(frozen=True)
class TraceContext:
    trace_id: str
    span_id: str
    trace_flags: str = "01"
    tracestate: str = ""

    def __post_init__(self) -> None:
        trace_id = str(self.trace_id).lower()
        span_id = str(self.span_id).lower()
        flags = str(self.trace_flags).lower()
        if not re.fullmatch(r"[0-9a-f]{32}", trace_id) or trace_id == _ZERO_TRACE_ID:
            raise ValueError(f"invalid W3C trace-id: {self.trace_id!r}")
        if not re.fullmatch(r"[0-9a-f]{16}", span_id) or span_id == _ZERO_SPAN_ID:
            raise ValueError(f"invalid W3C parent-id: {self.span_id!r}")
        if not re.fullmatch(r"[0-9a-f]{2}", flags):
            raise ValueError(f"invalid W3C trace-flags: {self.trace_flags!r}")
        object.__setattr__(self, "trace_id", trace_id)
        object.__setattr__(self, "span_id", span_id)
        object.__setattr__(self, "trace_flags", flags)

    @classmethod
    def new_root(cls, tracestate: str = "") -> "TraceContext":
        return cls(
            trace_id=_random_hex(16, _ZERO_TRACE_ID),
            span_id=_random_hex(8, _ZERO_SPAN_ID),
            trace_flags="01",
            tracestate=tracestate,
        )

    @classmethod
    def for_trace_id(
        cls, trace_id: str, tracestate: str = "", trace_flags: str = "01"
    ) -> "TraceContext":
        normalized = normalize_trace_id(trace_id)
        if normalized is None:
            raise ValueError(f"invalid W3C trace-id: {trace_id!r}")
        return cls(
            trace_id=normalized,
            span_id=_random_hex(8, _ZERO_SPAN_ID),
            trace_flags=trace_flags,
            tracestate=tracestate,
        )

    @classmethod
    def from_traceparent(cls, traceparent: str, tracestate: str = "") -> "TraceContext":
        match = _TRACEPARENT_RE.match(str(traceparent).strip().lower())
        if match is None:
            raise ValueError(f"invalid W3C traceparent: {traceparent!r}")
        version, trace_id, span_id, flags, _ = match.groups()
        if version == "ff":
            raise ValueError("invalid W3C traceparent version: ff")
        return cls(
            trace_id=trace_id, span_id=span_id, trace_flags=flags, tracestate=tracestate
        )

    @property
    def traceparent(self) -> str:
        return f"00-{self.trace_id}-{self.span_id}-{self.trace_flags}"

    def child(self) -> "TraceContext":
        return TraceContext(
            trace_id=self.trace_id,
            span_id=_random_hex(8, _ZERO_SPAN_ID),
            trace_flags=self.trace_flags,
            tracestate=self.tracestate,
        )

    def headers(self) -> dict[str, str]:
        headers = {TRACEPARENT_HEADER: self.traceparent}
        if self.tracestate:
            headers[TRACESTATE_HEADER] = self.tracestate
        return headers

    def to_dict(self) -> dict[str, str]:
        data = {
            "trace_id": self.trace_id,
            "span_id": self.span_id,
            "trace_flags": self.trace_flags,
            "traceparent": self.traceparent,
        }
        if self.tracestate:
            data["tracestate"] = self.tracestate
        return data


def _lower_headers(headers: Mapping[str, Any] | None) -> dict[str, Any]:
    if not headers:
        return {}
    return {str(key).lower(): value for key, value in headers.items()}


def trace_context_from_headers(
    headers: Mapping[str, Any] | None,
) -> TraceContext | None:
    lowered = _lower_headers(headers)
    traceparent = lowered.get(TRACEPARENT_HEADER)
    if not traceparent:
        return None
    try:
        return TraceContext.from_traceparent(
            str(traceparent), tracestate=str(lowered.get(TRACESTATE_HEADER) or "")
        )
    except ValueError:
        return None


def apply_trace_headers(
    headers: Mapping[str, Any] | None,
    base: TraceContext | None,
) -> tuple[dict[str, Any], TraceContext | None]:
    """Inject a W3C traceparent unless the caller already supplied one."""

    merged = dict(headers or {})
    existing = trace_context_from_headers(merged)
    if existing is not None:
        return merged, existing
    if any(key.lower() in (TRACEPARENT_HEADER, TRACESTATE_HEADER) for key in merged):
        return merged, None
    if base is None:
        return merged, None
    request_context = base.child()
    merged[TRACEPARENT_HEADER] = request_context.traceparent
    if request_context.tracestate and not any(
        key.lower() == TRACESTATE_HEADER for key in merged
    ):
        merged[TRACESTATE_HEADER] = request_context.tracestate
    return merged, request_context


def current_trace_context() -> TraceContext | None:
    return _CURRENT_TRACE_CONTEXT.get()


def set_trace_context(context: TraceContext | None) -> contextvars.Token:
    return _CURRENT_TRACE_CONTEXT.set(context)


def reset_trace_context(token: contextvars.Token) -> None:
    _CURRENT_TRACE_CONTEXT.reset(token)


def tempo_trace_url(trace_id: str, base_url: str | None = None) -> str:
    if not trace_id:
        return ""
    base = (base_url or "http://127.0.0.1:3200").rstrip("/")
    return f"{base}/api/traces/{trace_id}"
