from __future__ import annotations

import json
import threading
import time
import uuid
from contextlib import contextmanager
from dataclasses import dataclass, field
from datetime import datetime
from pathlib import Path
from typing import Any, Iterator

from .assertions import CheckResult, Checks, SdkAssertionError
from .config import SDKConfig
from .redact import Redactor
from .report import build_report_html, build_summary_markdown
from .state import StateTracker
from .trace import TraceRecorder, reset_current_case, set_current_case, utc_now
from .tracing import (
    TraceContext,
    current_trace_context,
    reset_trace_context,
    set_trace_context,
)


@dataclass
class CaseResult:
    name: str
    description: str = ""
    status: str = "passed"
    started_at: str = ""
    duration_ms: float = 0.0
    error: str | None = None
    checks: list[CheckResult] = field(default_factory=list)
    trace_seq_start: int = 0
    trace_seq_end: int = 0
    trace_id: str = ""

    def to_dict(self, redactor: Redactor) -> dict[str, Any]:
        checks = [redactor.redact(check.to_dict()) for check in self.checks]
        payload = {
            "name": self.name,
            "description": self.description,
            "status": self.status,
            "started_at": self.started_at,
            "duration_ms": self.duration_ms,
            "error": self.error,
            "checks": [],
            "trace_seq_start": self.trace_seq_start,
            "trace_seq_end": self.trace_seq_end,
            "trace_id": self.trace_id,
        }
        redacted = redactor.redact(payload)
        redacted["checks"] = checks
        return redacted


class CaseHandle:
    def __init__(self, name: str, checks: Checks):
        self.name = name
        self.checks = checks

    def __getattr__(self, item: str) -> Any:
        return getattr(self.checks, item)


class TestRun:
    """Test run context that maintains artifacts, trace, cases and reports."""

    def __init__(
        self,
        name: str = "test-run",
        *,
        artifacts_root: str | Path | None = None,
        config: SDKConfig | None = None,
        run_id: str | None = None,
        redactor: Redactor | None = None,
        verbose: bool = True,
        fail_fast: bool = False,
    ):
        self.config = config or SDKConfig.from_env()
        self.name = name
        self.verbose = verbose
        self.fail_fast = fail_fast
        self.redactor = redactor or Redactor()
        self.state = StateTracker()
        self.cases: list[CaseResult] = []
        self.run_error: str | None = None
        self.status = "running"
        self.started_at = utc_now()
        self._start_perf = time.perf_counter()
        root = Path(
            artifacts_root if artifacts_root is not None else self.config.artifacts_root
        )
        if run_id is None:
            stamp = datetime.now().strftime("%Y%m%d-%H%M%S")
            run_id = f"{stamp}-{uuid.uuid4().hex[:8]}"
        self.run_id = str(run_id)
        self.artifacts_dir = root / self.run_id
        self.artifacts_dir.mkdir(parents=True, exist_ok=True)
        self.trace_path = self.artifacts_dir / "trace.jsonl"
        self.summary_path = self.artifacts_dir / "summary.md"
        self.report_path = self.artifacts_dir / "report.html"
        self._trace_fh = open(self.trace_path, "w", encoding="utf-8")
        self.trace_context = TraceContext.new_root()
        self.recorder = TraceRecorder(self.redactor, self.state, sink=self._write_trace)
        self.recorder.default_trace_context = self.trace_context
        self._finalized = False
        self._finalize_lock = threading.Lock()

    def _write_trace(self, record: dict[str, Any]) -> None:
        handle = self._trace_fh
        if handle is None or handle.closed:
            return
        handle.write(json.dumps(record, ensure_ascii=False, default=str) + "\n")
        handle.flush()

    def current_trace_context(self) -> TraceContext:
        return current_trace_context() or self.trace_context

    def close_trace(self) -> None:
        handle = self._trace_fh
        if handle is not None and not handle.closed:
            try:
                handle.flush()
            finally:
                handle.close()

    @contextmanager
    def case(
        self,
        name: str,
        description: str = "",
        fail_fast: bool | None = None,
    ) -> Iterator[CaseHandle]:
        case_fail_fast = self.fail_fast if fail_fast is None else fail_fast
        checks = Checks(
            self.recorder, self.state, self.redactor, fail_fast=case_fail_fast
        )
        started_at = utc_now()
        started = time.perf_counter()
        seq_start = self.recorder.current_seq + 1
        token = set_current_case(name)
        case_trace_context = TraceContext.new_root()
        trace_token = set_trace_context(case_trace_context)
        error: str | None = None
        status = "passed"
        try:
            yield CaseHandle(name, checks)
        except Exception as exc:
            status = "failed"
            if isinstance(exc, SdkAssertionError):
                error = exc.result.failure_summary()
            else:
                error = f"{type(exc).__name__}: {exc}"
        finally:
            seq_end = self.recorder.current_seq
            reset_current_case(token)
            reset_trace_context(trace_token)
            if checks.failures:
                status = "failed"
                if not error:
                    summaries = [
                        check.failure_summary() for check in checks.failures[:3]
                    ]
                    error = "; ".join(summaries)
                    if len(checks.failures) > 3:
                        error += f"; ... {len(checks.failures) - 3} more"
            duration_ms = round((time.perf_counter() - started) * 1000.0, 3)
            result = CaseResult(
                name=name,
                description=description,
                status=status,
                started_at=started_at,
                duration_ms=duration_ms,
                error=error,
                checks=list(checks.results),
                trace_seq_start=seq_start,
                trace_seq_end=seq_end,
                trace_id=case_trace_context.trace_id,
            )
            self.cases.append(result)
            if self.verbose:
                mark = "PASS" if status == "passed" else "FAIL"
                print(f"[{mark}] {name} ({duration_ms:.1f} ms)")
                if status != "passed" and error:
                    print(f"       {self.redactor.redact(error)}")

    @contextmanager
    def step(
        self,
        name: str,
        *,
        method: str = "STATE",
        url: str = "",
        status: Any = None,
        request_summary: Any = None,
        response_summary: Any = None,
        trace_id: str | None = None,
        ok: bool = True,
        **extra: Any,
    ) -> Iterator[dict[str, Any]]:
        before = self.state.snapshot()
        started = time.perf_counter()
        holder: dict[str, Any] = {
            "response_summary": response_summary,
            "ok": ok,
            "error": None,
        }
        try:
            yield holder
        except Exception as exc:
            holder["ok"] = False
            holder["error"] = f"{type(exc).__name__}: {exc}"
            raise
        finally:
            self.recorder.record(
                kind="custom",
                name=name,
                method=method,
                url=url,
                status=status,
                duration_ms=(time.perf_counter() - started) * 1000.0,
                request_summary=request_summary,
                response_summary=holder.get("response_summary"),
                trace_id=trace_id,
                state_diff=self.state.diff(before),
                ok=holder.get("ok", ok),
                error=holder.get("error"),
                **extra,
            )

    def record_event(self, name: str, **fields: Any) -> dict[str, Any]:
        fields.setdefault("kind", "event")
        return self.recorder.record(name=name, **fields)

    def _build_payload(self, status: str, duration_ms: float) -> dict[str, Any]:
        payload = {
            "run_id": self.run_id,
            "name": self.name,
            "status": status,
            "started_at": self.started_at,
            "duration_ms": duration_ms,
            "run_error": self.run_error,
            "cases": [],
            "records": [],
        }
        redacted = self.redactor.redact(payload)
        redacted["cases"] = [
            case.to_dict(self.redactor) for case in self.cases
        ]
        redacted["records"] = [dict(record) for record in self.recorder.records]
        return redacted

    def finalize(self) -> "TestRun":
        with self._finalize_lock:
            if self._finalized:
                return self
            self.status = (
                "failed"
                if self.run_error or any(case.status != "passed" for case in self.cases)
                else "passed"
            )
            self.close_trace()
            duration_ms = round((time.perf_counter() - self._start_perf) * 1000.0, 3)
            payload = self._build_payload(self.status, duration_ms)
            self.summary_path.write_text(
                build_summary_markdown(payload), encoding="utf-8"
            )
            self.report_path.write_text(build_report_html(payload), encoding="utf-8")
            self._finalized = True
            if self.verbose:
                passed = sum(1 for case in self.cases if case.status == "passed")
                print(
                    f"{self.status.upper()} | Cases {passed}/{len(self.cases)} | "
                    f"Artifacts: {self.artifacts_dir}"
                )
            return self

    def __enter__(self) -> "TestRun":
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        if exc_type is not None and self.run_error is None:
            self.run_error = f"{exc_type.__name__}: {exc}"
        self.finalize()
        return False
