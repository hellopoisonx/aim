"""Report rendering for the AIM test SDK.

``report.html`` is rendered from the Jinja2 template in ``templates/report.html.j2``;
``summary.md`` is built from plain Python string joins.
"""

from __future__ import annotations

import json
from collections import defaultdict
from functools import lru_cache
from pathlib import Path
from typing import Any
from urllib.parse import urlsplit

from jinja2 import Environment, FileSystemLoader, StrictUndefined, select_autoescape
from markupsafe import Markup

from .charts import build_charts

TEMPLATE_DIR = Path(__file__).resolve().parent / "templates"
TEMPLATE_NAME = "report.html.j2"


def _pretty_json(value: Any, limit: int = 6000) -> str:
    if value is None:
        return ""
    if isinstance(value, str):
        text = value
    else:
        text = json.dumps(value, ensure_ascii=False, indent=2, default=str)
    if len(text) > limit:
        omitted = len(text) - limit
        text = f"{text[:limit]}\n...<truncated {omitted} chars>"
    return text


def _inline(value: Any, limit: int = 300) -> str:
    text = "" if value is None else str(value)
    text = " ".join(text.split())
    if len(text) > limit:
        return text[:limit] + "..."
    return text


def _pre(value: Any, css_class: str = "json") -> str:
    text = _pretty_json(value)
    if not text:
        return '<span class="muted">—</span>'
    escaped = (
        text.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
    )
    return f'<pre class="{css_class}">{escaped}</pre>'


def _case_root_cause(case: dict[str, Any]) -> str:
    failing = [check for check in case.get("checks", []) if not check.get("passed")]
    if failing:
        first = failing[0]
        detail = (
            first.get("error")
            or first.get("message")
            or first.get("name")
            or "assertion failed"
        )
        step_parts = []
        if first.get("step_id"):
            step_parts.append(f"step #{first['step_id']}")
        if first.get("method"):
            step_parts.append(str(first["method"]))
        if first.get("url"):
            step_parts.append(str(first["url"]))
        suffix = f" ({' '.join(step_parts)})" if step_parts else ""
        more = f"; 共 {len(failing)} 个断言失败" if len(failing) > 1 else ""
        return f"断言 `{first.get('name', 'check')}` 失败: {detail}{suffix}{more}"
    if case.get("error"):
        return str(case["error"])
    return "unknown failure"


def _case_steps(
    case: dict[str, Any], records: list[dict[str, Any]]
) -> list[dict[str, Any]]:
    start = case.get("trace_seq_start")
    end = case.get("trace_seq_end")
    selected = []
    for record in records:
        seq = record.get("seq") or 0
        if start and end and start <= seq <= end:
            selected.append(record)
        elif record.get("case") and record.get("case") == case.get("name"):
            selected.append(record)
    return selected


def _check_ratio(checks: list[dict[str, Any]]) -> str:
    failed = sum(1 for check in checks if not check.get("passed"))
    return f"{len(checks) - failed}/{len(checks)}"


def _call_records(records: list[dict[str, Any]]) -> list[dict[str, Any]]:
    return [
        record
        for record in records
        if record.get("kind") in ("http", "ws")
        and record.get("method") not in ("WS_DISCONNECT",)
    ]


def build_mermaid_diagram(payload: dict[str, Any]) -> str:
    records = payload.get("records", [])
    calls = _call_records(records)
    if not calls:
        return ""
    trace_groups: dict[str, list[dict[str, Any]]] = defaultdict(list)
    case_groups: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for record in calls:
        if record.get("trace_id"):
            trace_groups[str(record["trace_id"])].append(record)
        case_groups[str(record.get("case") or "")].append(record)
    has_chain = any(len(group) >= 2 for group in trace_groups.values()) or any(
        len(group) >= 2 for group in case_groups.values()
    )
    if not has_chain:
        return ""
    lines = [
        "sequenceDiagram",
        "    participant C as Test Client",
        "    participant G as Gateway",
    ]
    for index, record in enumerate(calls[:30]):
        method = str(record.get("method") or "")
        url = str(record.get("url") or "")
        path = urlsplit(url).path if url.startswith(("http://", "https://")) else url
        status = record.get("status")
        duration = record.get("duration_ms")
        frame_type = record.get("frame_type")
        if record.get("kind") == "ws":
            label = method
            if frame_type:
                label = f"{method} {frame_type}"
            if status is not None:
                label = f"{label} status={status}"
        else:
            label = f"{method} {path}"
            if status is not None:
                label = f"{label} -> {status}"
            if duration is not None:
                label = f"{label} ({duration}ms)"
        label = " ".join(label.replace(";", ",").split())[:140]
        if record.get("direction") == "recv" or method == "WS_RECV":
            lines.append(f"    G-->>C: {label}")
        else:
            lines.append(f"    C->>G: {label}")
        if record.get("trace_id"):
            lines.append(
                f"    Note over C,G: trace_id={_inline(record['trace_id'], 80)}"
            )
        if index == 29 and len(calls) > 30:
            lines.append(
                f"    Note over C,G: ... {len(calls) - 30} more calls truncated"
            )
    return "\n".join(lines)


def build_summary_markdown(payload: dict[str, Any]) -> str:
    name = payload.get("name") or payload.get("run_id") or "test-run"
    status = payload.get("status", "unknown")
    cases = payload.get("cases", [])
    records = payload.get("records", [])
    failed_cases = [case for case in cases if case.get("status") != "passed"]
    passed_cases = len(cases) - len(failed_cases)
    checks = [check for case in cases for check in case.get("checks", [])]
    failed_checks = [check for check in checks if not check.get("passed")]
    http_steps = sum(1 for record in records if record.get("kind") == "http")
    ws_steps = sum(1 for record in records if record.get("kind") == "ws")
    lines: list[str] = [f"# Test Summary: {name}", ""]
    lines.append(f"- Run ID: `{payload.get('run_id', '')}`")
    lines.append(f"- Status: **{str(status).upper()}**")
    lines.append(f"- Started: {payload.get('started_at', '')}")
    lines.append(f"- Duration: {payload.get('duration_ms', 0)} ms")
    lines.append(f"- Cases: {passed_cases} passed / {len(cases)} total")
    lines.append(
        f"- Checks: {len(checks) - len(failed_checks)} passed / {len(checks)} total"
    )
    lines.append(f"- Steps: {len(records)} records (HTTP {http_steps}, WS {ws_steps})")
    if payload.get("run_error"):
        lines.append(f"- Run error: `{payload['run_error']}`")
    lines.extend(
        [
            "",
            "## Cases",
            "",
            "| Case | Status | Duration (ms) | Checks | Trace ID | Error |",
            "| --- | --- | ---: | --- | --- | --- |",
        ]
    )
    for case in cases:
        case_checks = case.get("checks", [])
        case_failed = sum(1 for check in case_checks if not check.get("passed"))
        check_text = f"{len(case_checks) - case_failed}/{len(case_checks)}"
        error_text = _inline(case.get("error", ""), 160) or "—"
        lines.append(
            f"| {_inline(case.get('name', ''), 120)} | {case.get('status', '')} | "
            f"{case.get('duration_ms', 0)} | {check_text} | "
            f"{case.get('trace_id', '')} | {error_text} |"
        )
    if failed_cases:
        lines.extend(["", "## Failed Cases"])
        for case in failed_cases:
            lines.extend(["", f"### {case.get('name', '')}"])
            if case.get("description"):
                lines.append(f"{case['description']}")
            lines.append(f"- Root cause: {_case_root_cause(case)}")
            if case.get("trace_id"):
                lines.append(f"- Trace ID: `{case.get('trace_id')}`")
            failing_checks = [
                check for check in case.get("checks", []) if not check.get("passed")
            ]
            if failing_checks:
                lines.append("- Failing checks:")
                for check in failing_checks:
                    lines.append(
                        f"  - **{check.get('name', 'check')}**: {_inline(check.get('error') or check.get('message') or 'assertion failed', 400)}"
                    )
                    if (
                        check.get("expected") is not None
                        or check.get("actual") is not None
                    ):
                        lines.append(
                            f"    - expected: `{_inline(check.get('expected'), 300)}`"
                        )
                        lines.append(
                            f"    - actual: `{_inline(check.get('actual'), 300)}`"
                        )
                    if check.get("step_id") or check.get("url"):
                        lines.append(
                            f"    - step: #{check.get('step_id')} {check.get('method', '')} "
                            f"{check.get('url', '')} trace_id={check.get('trace_id')}"
                        )
                    if check.get("evidence"):
                        lines.append("    - evidence:")
                        lines.append("      ```json")
                        for evidence_line in _pretty_json(
                            check.get("evidence"), 2000
                        ).splitlines():
                            lines.append(f"      {evidence_line}")
                        lines.append("      ```")
                    if check.get("curl"):
                        lines.append("    - request snippet:")
                        lines.append("      ```bash")
                        lines.append(f"      {check['curl']}")
                        lines.append("      ```")
            case_steps = _case_steps(case, records)
            if case_steps:
                lines.extend(
                    [
                        "",
                        "| # | Method | URL | Status | Duration (ms) | Trace ID | State Diff |",
                        "| ---: | --- | --- | --- | ---: | --- | --- |",
                    ]
                )
                for record in case_steps:
                    lines.append(
                        f"| {record.get('seq')} | {record.get('method', '')} | "
                        f"{_inline(record.get('url', ''), 120)} | {record.get('status', '')} | "
                        f"{record.get('duration_ms', '')} | {record.get('trace_id') or ''} | "
                        f"{_inline(json.dumps(record.get('state_diff') or {}, ensure_ascii=False), 120)} |"
                    )
    mermaid = build_mermaid_diagram(payload)
    if mermaid:
        lines.extend(["", "## 调用时序", "", "```mermaid", mermaid, "```"])
    lines.extend(
        [
            "",
            "## Artifacts",
            "",
            "- `trace.jsonl`",
            "- `summary.md`",
            "- `report.html`",
            "",
        ]
    )
    return "\n".join(lines)


@lru_cache(maxsize=1)
def _template_env() -> Environment:
    env = Environment(
        loader=FileSystemLoader(str(TEMPLATE_DIR)),
        autoescape=select_autoescape(
            enabled_extensions=("html", "j2"),
            default_for_string=True,
            default=True,
        ),
        undefined=StrictUndefined,
        trim_blocks=True,
        lstrip_blocks=True,
    )
    env.filters["pretty_json"] = lambda value: Markup(_pre(value))
    env.filters["curl_block"] = lambda value: Markup(_pre(value, "curl"))
    env.filters["check_ratio"] = _check_ratio
    env.filters["root_cause"] = _case_root_cause
    env.filters["case_steps"] = _case_steps
    env.filters["chart_svg"] = lambda value: Markup(value or "")
    return env


def build_report_html(payload: dict[str, Any]) -> str:
    name = payload.get("name") or payload.get("run_id") or "test-run"
    status = str(payload.get("status", "unknown"))
    cases = payload.get("cases", [])
    records = payload.get("records", [])
    failed_cases = [case for case in cases if case.get("status") != "passed"]
    passed_cases = len(cases) - len(failed_cases)
    checks = [check for case in cases for check in case.get("checks", [])]
    failed_checks = [check for check in checks if not check.get("passed")]
    statuses = sorted(
        {
            str(record.get("status"))
            for record in records
            if record.get("status") is not None
        }
    )
    kinds = sorted({str(record.get("kind") or "") for record in records})
    template = _template_env().get_template(TEMPLATE_NAME)
    return template.render(
        name=name,
        run_id=payload.get("run_id", ""),
        status=status,
        status_class="pass" if status == "passed" else "fail",
        started_at=payload.get("started_at", ""),
        duration_ms=payload.get("duration_ms", 0),
        run_error=payload.get("run_error"),
        stats={
            "cases_passed": passed_cases,
            "cases_total": len(cases),
            "checks_passed": len(checks) - len(failed_checks),
            "checks_total": len(checks),
            "steps_total": len(records),
            "failed_cases": len(failed_cases),
        },
        cases=cases,
        failed_cases=failed_cases,
        records=records,
        statuses=statuses,
        kinds=kinds,
        mermaid=build_mermaid_diagram(payload),
        charts=build_charts(payload),
    )
