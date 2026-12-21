from __future__ import annotations

import re
import time
from dataclasses import dataclass
from typing import Any, Callable

from .redact import Redactor
from .state import StateTracker
from .trace import TraceRecorder


class SdkAssertionError(AssertionError):
    def __init__(self, result: "CheckResult"):
        self.result = result
        super().__init__(result.failure_summary())


@dataclass
class CheckResult:
    name: str
    passed: bool
    message: str = ""
    expected: Any = None
    actual: Any = None
    evidence: Any = None
    step_id: int | None = None
    method: str = ""
    url: str = ""
    curl: str = ""
    trace_id: str | None = None
    duration_ms: float = 0.0
    error: str = ""

    def failure_summary(self) -> str:
        text = self.message or self.name or "assertion failed"
        if self.expected is not None or self.actual is not None:
            text = f"{text}: expected={self.expected!r}, actual={self.actual!r}"
        if self.error:
            text = f"{text} ({self.error})"
        return text

    def to_dict(self) -> dict[str, Any]:
        return {
            "name": self.name,
            "passed": self.passed,
            "message": self.message,
            "expected": self.expected,
            "actual": self.actual,
            "evidence": self.evidence,
            "step_id": self.step_id,
            "method": self.method,
            "url": self.url,
            "curl": self.curl,
            "trace_id": self.trace_id,
            "duration_ms": self.duration_ms,
            "error": self.error,
        }


def _step_details(step: Any, recorder: TraceRecorder) -> dict[str, Any]:
    if step is None:
        step = recorder.last_call()
    if step is None:
        return {"step_id": None, "method": "", "url": "", "curl": "", "trace_id": None}
    if isinstance(step, dict):
        record = step
    else:
        record = getattr(step, "step", None)
        if not isinstance(record, dict):
            record = {
                "seq": getattr(step, "step_id", None),
                "method": getattr(step, "method", ""),
                "url": getattr(step, "url", ""),
                "curl": getattr(step, "curl", ""),
                "trace_id": getattr(step, "trace_id", None),
            }
    return {
        "step_id": record.get("seq", record.get("step_id")),
        "method": record.get("method", ""),
        "url": record.get("url", ""),
        "curl": record.get("curl", ""),
        "trace_id": record.get("trace_id"),
    }


def _extract_path(value: Any, path: str) -> Any:
    tokens = re.findall(r"([^.\[\]]+)|\[(\d+)\]", path)
    current = value
    for key, index in tokens:
        if key:
            if isinstance(current, dict):
                current = current[key]
            else:
                current = getattr(current, key)
        else:
            current = current[int(index)]
    return current


class Checks:
    """Assertion primitives that record evidence before judging a condition."""

    def __init__(
        self,
        recorder: TraceRecorder,
        state: StateTracker,
        redactor: Redactor | None = None,
        *,
        fail_fast: bool = False,
    ):
        self.recorder = recorder
        self.state = state
        self.redactor = redactor or recorder.redactor
        self.fail_fast = fail_fast
        self.results: list[CheckResult] = []

    @property
    def failures(self) -> list[CheckResult]:
        return [result for result in self.results if not result.passed]

    @property
    def passed(self) -> bool:
        return not self.failures

    def check(
        self,
        condition: Any,
        *,
        name: str = "check",
        message: str = "",
        expected: Any = None,
        actual: Any = None,
        evidence: Any = None,
        step: Any = None,
        hard: bool | None = None,
        duration_ms: float | None = None,
    ) -> bool:
        started = time.perf_counter()
        details = _step_details(step, self.recorder)
        state_snapshot = self.state.snapshot()
        if evidence is None:
            evidence_payload: Any = {"state": state_snapshot}
        else:
            evidence_payload = {"state": state_snapshot, "detail": evidence}
        passed = bool(condition)
        elapsed = (
            duration_ms
            if duration_ms is not None
            else (time.perf_counter() - started) * 1000.0
        )
        result = CheckResult(
            name=name,
            passed=passed,
            message=message,
            expected=expected,
            actual=actual,
            evidence=evidence_payload,
            step_id=details["step_id"],
            method=details["method"],
            url=details["url"],
            curl=details["curl"],
            trace_id=details["trace_id"],
            duration_ms=round(elapsed, 3),
        )
        self.results.append(result)
        self.recorder.record_assert(
            name=name,
            passed=passed,
            message=result.failure_summary() if not passed else "",
            expected=expected,
            actual=actual,
            evidence=evidence_payload,
            step_id=details["step_id"],
            method=details["method"],
            url=details["url"],
            curl=details["curl"],
            trace_id=details["trace_id"],
            duration_ms=elapsed,
        )
        should_raise = hard if hard is not None else self.fail_fast
        if not passed and should_raise:
            raise SdkAssertionError(result)
        return passed

    def equal(
        self, actual: Any, expected: Any, message: str = "", **kwargs: Any
    ) -> bool:
        kwargs.setdefault("name", "equal")
        return self.check(
            actual == expected,
            message=message or "values are not equal",
            expected=expected,
            actual=actual,
            **kwargs,
        )

    def not_equal(
        self, actual: Any, expected: Any, message: str = "", **kwargs: Any
    ) -> bool:
        kwargs.setdefault("name", "not_equal")
        return self.check(
            actual != expected,
            message=message or "values unexpectedly equal",
            expected=expected,
            actual=actual,
            **kwargs,
        )

    def truthy(self, actual: Any, message: str = "", **kwargs: Any) -> bool:
        kwargs.setdefault("name", "truthy")
        return self.check(
            bool(actual),
            message=message or "value is not truthy",
            expected="truthy",
            actual=actual,
            **kwargs,
        )

    def falsy(self, actual: Any, message: str = "", **kwargs: Any) -> bool:
        kwargs.setdefault("name", "falsy")
        return self.check(
            not bool(actual),
            message=message or "value is not falsy",
            expected="falsy",
            actual=actual,
            **kwargs,
        )

    def is_none(self, actual: Any, message: str = "", **kwargs: Any) -> bool:
        kwargs.setdefault("name", "is_none")
        return self.check(
            actual is None,
            message=message or "value is not None",
            expected=None,
            actual=actual,
            **kwargs,
        )

    def is_not_none(self, actual: Any, message: str = "", **kwargs: Any) -> bool:
        kwargs.setdefault("name", "is_not_none")
        return self.check(
            actual is not None,
            message=message or "value is None",
            expected="not None",
            actual=actual,
            **kwargs,
        )

    def contains(
        self, container: Any, item: Any, message: str = "", **kwargs: Any
    ) -> bool:
        kwargs.setdefault("name", "contains")
        try:
            condition = item in container
        except TypeError:
            condition = False
        return self.check(
            condition,
            message=message or "container does not contain item",
            expected=item,
            actual=container,
            **kwargs,
        )

    def not_contains(
        self, container: Any, item: Any, message: str = "", **kwargs: Any
    ) -> bool:
        kwargs.setdefault("name", "not_contains")
        try:
            condition = item not in container
        except TypeError:
            condition = True
        return self.check(
            condition,
            message=message or "container unexpectedly contains item",
            expected=f"not {item!r}",
            actual=container,
            **kwargs,
        )

    def in_(
        self, member: Any, container: Any, message: str = "", **kwargs: Any
    ) -> bool:
        kwargs.setdefault("name", "in")
        try:
            condition = member in container
        except TypeError:
            condition = False
        return self.check(
            condition,
            message=message or "member is not in container",
            expected=container,
            actual=member,
            **kwargs,
        )

    def status(
        self, response: Any, expected: Any, message: str = "", **kwargs: Any
    ) -> bool:
        if "step" not in kwargs:
            kwargs["step"] = response
        kwargs.setdefault("name", "http_status")
        actual = getattr(response, "status_code", None)
        if isinstance(expected, (set, frozenset, list, tuple)):
            condition = actual in expected
        else:
            condition = actual == expected
        return self.check(
            condition,
            message=message or "unexpected HTTP status",
            expected=expected,
            actual=actual,
            **kwargs,
        )

    def api_ok(self, response: Any, message: str = "", **kwargs: Any) -> bool:
        if "step" not in kwargs:
            kwargs["step"] = response
        kwargs.setdefault("name", "api_ok")
        status_code = getattr(response, "status_code", None)
        api_code = getattr(response, "api_code", None)
        api_message = getattr(response, "api_message", None)
        condition = (
            status_code is not None and 200 <= status_code < 300 and api_code == 0
        )
        return self.check(
            condition,
            message=message or "API response is not successful",
            expected={"status": "2xx", "code": 0},
            actual={"status": status_code, "code": api_code, "msg": api_message},
            **kwargs,
        )

    def api_error(
        self,
        response: Any,
        *,
        code: int | None = None,
        http_status: int | None = None,
        message: str = "",
        **kwargs: Any,
    ) -> bool:
        if "step" not in kwargs:
            kwargs["step"] = response
        kwargs.setdefault("name", "api_error")
        status_code = getattr(response, "status_code", None)
        api_code = getattr(response, "api_code", None)
        api_message = getattr(response, "api_message", None)
        if code is not None:
            condition = api_code == code
            expected: Any = {"code": code}
        elif http_status is not None:
            condition = status_code == http_status
            expected = {"status": http_status}
        else:
            condition = not (
                status_code is not None and 200 <= status_code < 300 and api_code == 0
            )
            expected = "error response"
        return self.check(
            condition,
            message=message or "expected an API error",
            expected=expected,
            actual={"status": status_code, "code": api_code, "msg": api_message},
            **kwargs,
        )

    def header(
        self,
        response: Any,
        header_name: str,
        expected: Any = None,
        message: str = "",
        **kwargs: Any,
    ) -> bool:
        if "step" not in kwargs:
            kwargs["step"] = response
        kwargs.setdefault("name", f"header:{header_name}")
        headers = getattr(response, "headers", {}) or {}
        lowered = {str(key).lower(): value for key, value in headers.items()}
        actual = lowered.get(header_name.lower())
        condition = actual is not None if expected is None else actual == expected
        return self.check(
            condition,
            message=message or f"unexpected header {header_name}",
            expected=expected if expected is not None else "present",
            actual=actual,
            **kwargs,
        )

    def json_field(
        self,
        data: Any,
        path: str,
        expected: Any = None,
        message: str = "",
        **kwargs: Any,
    ) -> bool:
        kwargs.setdefault("name", f"field:{path}")
        try:
            actual = _extract_path(data, path)
            missing = False
        except (KeyError, IndexError, TypeError, AttributeError) as exc:
            actual = None
            missing = True
            kwargs.setdefault("evidence", {"path": path, "extract_error": str(exc)})
        if expected is None:
            condition = not missing and actual is not None
            expected_value: Any = "present"
        else:
            condition = not missing and actual == expected
            expected_value = expected
        return self.check(
            condition,
            message=message or f"unexpected value at {path}",
            expected=expected_value,
            actual=actual,
            **kwargs,
        )

    def field(
        self,
        data: Any,
        path: str,
        expected: Any = None,
        message: str = "",
        **kwargs: Any,
    ) -> bool:
        return self.json_field(data, path, expected, message=message, **kwargs)

    def fail(self, message: str, **kwargs: Any) -> bool:
        kwargs.setdefault("name", "fail")
        return self.check(False, message=message, **kwargs)

    def eventually(
        self,
        fn: Callable[[], Any],
        *,
        timeout: float = 5.0,
        interval: float = 0.1,
        description: str = "condition",
        message: str = "",
        evidence: Any = None,
        step: Any = None,
        hard: bool | None = None,
    ) -> bool:
        started = time.perf_counter()
        deadline = started + timeout
        attempts: list[dict[str, Any]] = []
        passed = False
        attempt = 0
        while True:
            attempt += 1
            attempt_record: dict[str, Any] = {"attempt": attempt}
            try:
                value = fn()
                if (
                    isinstance(value, tuple)
                    and len(value) == 2
                    and isinstance(value[0], bool)
                ):
                    ok, detail = bool(value[0]), value[1]
                else:
                    ok, detail = bool(value), value
                passed = ok
                attempt_record["ok"] = True
                attempt_record["value"] = detail
            except Exception as exc:
                passed = False
                attempt_record["ok"] = False
                attempt_record["error"] = f"{type(exc).__name__}: {exc}"
            attempts.append(attempt_record)
            if passed:
                break
            if time.perf_counter() >= deadline:
                break
            time.sleep(min(interval, max(0.0, deadline - time.perf_counter())))
        elapsed_ms = (time.perf_counter() - started) * 1000.0
        detail = {
            "attempts": attempts,
            "elapsed_ms": round(elapsed_ms, 3),
            "description": description,
        }
        if evidence is not None:
            detail["evidence"] = evidence
        return self.check(
            passed,
            name="eventually",
            message=message
            or (
                f"{description} did not become true within {timeout}s "
                f"({len(attempts)} attempts)"
            ),
            expected=description,
            actual=attempts[-1] if attempts else None,
            evidence=detail,
            step=step,
            hard=hard,
            duration_ms=elapsed_ms,
        )
