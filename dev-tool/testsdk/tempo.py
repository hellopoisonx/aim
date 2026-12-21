from __future__ import annotations

import base64
import re
import time
from dataclasses import dataclass, field
from typing import Any, Callable, Mapping

from .config import SDKConfig
from .http import HttpClient
from .redact import Redactor
from .state import StateTracker
from .trace import TraceRecorder


class TempoTimeoutError(RuntimeError):
    def __init__(self, trace_id: str, timeout: float, spans: list["TempoSpan"]):
        self.trace_id = trace_id
        self.timeout = timeout
        self.spans = spans
        names = ", ".join(span.name for span in spans) or "no spans"
        super().__init__(
            f"timed out waiting for Tempo trace {trace_id} after {timeout}s ({names})"
        )


@dataclass
class TempoSpan:
    name: str
    trace_id: str = ""
    span_id: str = ""
    parent_span_id: str = ""
    attributes: dict[str, Any] = field(default_factory=dict)
    raw: dict[str, Any] = field(default_factory=dict, repr=False)

    def attr(self, key: str, default: Any = None) -> Any:
        return self.attributes.get(key, default)


def _decode_id(value: Any) -> str:
    if value is None:
        return ""
    text = str(value).strip()
    if not text:
        return ""
    if re.fullmatch(r"[0-9a-fA-F]{16}|[0-9a-fA-F]{32}", text):
        return text.lower()
    try:
        raw = base64.b64decode(text, validate=True)
    except Exception:
        return text
    if len(raw) in (8, 16):
        return raw.hex()
    return text


def _decode_otel_value(value: Any) -> Any:
    if not isinstance(value, Mapping):
        return value
    if "stringValue" in value:
        return value["stringValue"]
    if "boolValue" in value:
        return bool(value["boolValue"])
    if "intValue" in value:
        raw = value["intValue"]
        try:
            return int(raw)
        except (TypeError, ValueError):
            return raw
    if "doubleValue" in value:
        try:
            return float(value["doubleValue"])
        except (TypeError, ValueError):
            return value["doubleValue"]
    if "bytesValue" in value:
        return value["bytesValue"]
    if "arrayValue" in value:
        array = value["arrayValue"]
        if isinstance(array, Mapping):
            return [_decode_otel_value(item) for item in array.get("values", [])]
        return array
    if "kvlistValue" in value:
        kvlist = value["kvlistValue"]
        if isinstance(kvlist, Mapping):
            return _decode_attributes(kvlist.get("values", []))
        return kvlist
    return value


def _decode_attributes(attributes: Any) -> dict[str, Any]:
    if attributes is None:
        return {}
    if isinstance(attributes, Mapping):
        return {
            str(key): _decode_otel_value(value) for key, value in attributes.items()
        }
    result: dict[str, Any] = {}
    if isinstance(attributes, list):
        for item in attributes:
            if not isinstance(item, Mapping):
                continue
            key = item.get("key")
            if key is None:
                continue
            result[str(key)] = _decode_otel_value(item.get("value"))
    return result


def _parse_span(raw: Mapping[str, Any]) -> TempoSpan:
    return TempoSpan(
        name=str(raw.get("name") or ""),
        trace_id=_decode_id(raw.get("traceId") or raw.get("trace_id")),
        span_id=_decode_id(raw.get("spanId") or raw.get("span_id")),
        parent_span_id=_decode_id(
            raw.get("parentSpanId") or raw.get("parent_span_id") or ""
        ),
        attributes=_decode_attributes(raw.get("attributes")),
        raw=dict(raw),
    )


def parse_tempo_spans(payload: Any) -> list[TempoSpan]:
    spans: list[TempoSpan] = []

    def _walk(node: Any) -> None:
        if isinstance(node, Mapping):
            node_spans = node.get("spans")
            if isinstance(node_spans, list):
                for item in node_spans:
                    if isinstance(item, Mapping) and "name" in item:
                        spans.append(_parse_span(item))
            for key, value in node.items():
                if key == "spans":
                    continue
                _walk(value)
        elif isinstance(node, list):
            for item in node:
                _walk(item)

    _walk(payload)
    return spans


class TempoClient:
    """Tempo HTTP API primitive for end-to-end trace verification."""

    def __init__(
        self,
        base_url: str | None = None,
        *,
        recorder: TraceRecorder | None = None,
        state: StateTracker | None = None,
        redactor: Redactor | None = None,
        timeout: float = 10.0,
    ):
        self.base_url = (base_url or SDKConfig.from_env().tempo_url).rstrip("/")
        self.http = HttpClient(
            self.base_url,
            recorder=recorder,
            state=state,
            redactor=redactor,
            timeout=timeout,
            propagate_trace=False,
            name="tempo",
        )

    def get_trace(self, trace_id: str) -> list[TempoSpan]:
        response = self.http.get(f"/api/traces/{trace_id}", propagate_trace=False)
        if response.status_code != 200:
            return []
        return parse_tempo_spans(response.body)

    def wait_for_trace(
        self,
        trace_id: str,
        *,
        predicate: Callable[[list[TempoSpan]], bool] | None = None,
        timeout: float = 15.0,
        interval: float = 0.5,
    ) -> list[TempoSpan]:
        deadline = time.monotonic() + timeout
        spans: list[TempoSpan] = []
        while True:
            spans = self.get_trace(trace_id)
            if spans and (predicate is None or predicate(spans)):
                return spans
            if time.monotonic() >= deadline:
                raise TempoTimeoutError(trace_id, timeout, spans)
            time.sleep(max(0.0, min(interval, deadline - time.monotonic())))

    def close(self) -> None:
        self.http.close()

    def __enter__(self) -> "TempoClient":
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        self.close()
        return False


def tempo_span_names(spans: list[TempoSpan]) -> list[str]:
    return [span.name for span in spans]
