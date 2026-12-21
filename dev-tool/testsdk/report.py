from __future__ import annotations

import html
import json
from collections import defaultdict
from typing import Any
from urllib.parse import urlsplit


def _esc(value: Any) -> str:
    return html.escape("" if value is None else str(value), quote=True)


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
    return f'<pre class="{css_class}">{_esc(text)}</pre>'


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


def _step_rows_html(records: list[dict[str, Any]]) -> str:
    rows = []
    for record in records:
        status = record.get("status")
        status_text = "" if status is None else str(status)
        method = str(record.get("method") or "")
        url = str(record.get("url") or "")
        endpoint = f"{method} {url}".strip().lower()
        duration = record.get("duration_ms")
        duration_attr = "" if duration is None else str(duration)
        kind = str(record.get("kind") or "")
        case_name = str(record.get("case") or "")
        ok = bool(record.get("ok", True))
        error = record.get("error")
        extra = ""
        if record.get("curl"):
            extra += _pre(record.get("curl"), "curl")
        if error:
            extra += f'<div class="error-text">{_esc(error)}</div>'
        rows.append(
            "<tr "
            f'data-status="{_esc(status_text)}" '
            f'data-endpoint="{_esc(endpoint)}" '
            f'data-duration="{_esc(duration_attr)}" '
            f'data-kind="{_esc(kind)}" '
            f'data-case="{_esc(case_name.lower())}">'
            f"<td>{_esc(record.get('seq', ''))}</td>"
            f"<td>{_esc(case_name)}</td>"
            f'<td><span class="kind kind-{_esc(kind)}">{_esc(kind or "-")}</span></td>'
            f"<td>{_esc(method)}</td>"
            f'<td class="url">{_esc(url)}</td>'
            f"<td>{_esc(status_text)}</td>"
            f'<td class="num">{_esc(duration_attr)}</td>'
            f"<td>{_esc(record.get('trace_id') or '')}</td>"
            f"<td>{'<span class="ok">ok</span>' if ok else '<span class="fail">fail</span>'}</td>"
            f"<td>{_pre(record.get('request_summary'))}</td>"
            f"<td>{_pre(record.get('response_summary'))}</td>"
            f"<td>{_pre(record.get('state_diff'))}</td>"
            f"<td>{_pre(record.get('name'))}{extra}</td>"
            "</tr>"
        )
    return "\n".join(rows)


def _case_rows_html(cases: list[dict[str, Any]]) -> str:
    rows = []
    for case in cases:
        checks = case.get("checks", [])
        failed_checks = [check for check in checks if not check.get("passed")]
        status = str(case.get("status", ""))
        badge_class = "pass" if status == "passed" else "fail"
        rows.append(
            "<tr>"
            f"<td>{_esc(case.get('name', ''))}</td>"
            f'<td><span class="badge {badge_class}">{_esc(status)}</span></td>'
            f'<td class="num">{_esc(case.get("duration_ms", 0))}</td>'
            f"<td>{len(checks) - len(failed_checks)}/{len(checks)}</td>"
            f"<td>{_esc(case.get('error') or '')}</td>"
            "</tr>"
        )
    return "\n".join(rows)


def _failures_html(cases: list[dict[str, Any]], records: list[dict[str, Any]]) -> str:
    failed_cases = [case for case in cases if case.get("status") != "passed"]
    if not failed_cases:
        return '<p class="muted">没有失败用例。</p>'
    blocks = []
    for case in failed_cases:
        failing_checks = [
            check for check in case.get("checks", []) if not check.get("passed")
        ]
        check_blocks = []
        for check in failing_checks:
            parts = [
                f"<h4>{_esc(check.get('name', 'check'))}</h4>",
                f"<p>{_esc(check.get('error') or check.get('message') or '')}</p>",
            ]
            if check.get("expected") is not None or check.get("actual") is not None:
                parts.append(
                    '<div class="kv">'
                    f'<div><span class="muted">expected</span>{_pre(check.get("expected"))}</div>'
                    f'<div><span class="muted">actual</span>{_pre(check.get("actual"))}</div>'
                    "</div>"
                )
            if check.get("step_id") or check.get("url"):
                parts.append(
                    f'<p class="meta">step #{_esc(check.get("step_id"))} '
                    f"{_esc(check.get('method', ''))} {_esc(check.get('url', ''))} "
                    f"trace_id={_esc(check.get('trace_id') or '')}</p>"
                )
            if check.get("evidence"):
                parts.append(
                    f'<span class="muted">evidence</span>{_pre(check.get("evidence"))}'
                )
            if check.get("curl"):
                parts.append(
                    f'<span class="muted">request snippet</span>{_pre(check.get("curl"), "curl")}'
                )
            check_blocks.append('<div class="check-fail">' + "".join(parts) + "</div>")
        case_steps = _case_steps(case, records)
        step_table = ""
        if case_steps:
            rows = []
            for record in case_steps:
                rows.append(
                    "<tr>"
                    f"<td>{_esc(record.get('seq'))}</td>"
                    f"<td>{_esc(record.get('method', ''))}</td>"
                    f'<td class="url">{_esc(record.get("url", ""))}</td>'
                    f"<td>{_esc(record.get('status'))}</td>"
                    f'<td class="num">{_esc(record.get("duration_ms"))}</td>'
                    f"<td>{_esc(record.get('trace_id') or '')}</td>"
                    f"<td>{_pre(record.get('state_diff'))}</td>"
                    "</tr>"
                )
            step_table = (
                '<table class="compact"><thead><tr>'
                "<th>#</th><th>Method</th><th>URL</th><th>Status</th>"
                "<th>Duration (ms)</th><th>Trace ID</th><th>State Diff</th>"
                f"</tr></thead><tbody>{''.join(rows)}</tbody></table>"
            )
        blocks.append(
            '<article class="failure-case">'
            f"<h3>{_esc(case.get('name', ''))}</h3>"
            f'<p class="root-cause"><strong>Root cause:</strong> {_esc(_case_root_cause(case))}</p>'
            f"{''.join(check_blocks) if check_blocks else ''}"
            f"{step_table}"
            "</article>"
        )
    return "\n".join(blocks)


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
    status_options = '<option value="">全部状态码</option>' + "".join(
        f'<option value="{_esc(value)}">{_esc(value)}</option>' for value in statuses
    )
    kind_options = '<option value="">全部类型</option>' + "".join(
        f'<option value="{_esc(value)}">{_esc(value)}</option>' for value in kinds
    )
    status_class = "pass" if status == "passed" else "fail"
    run_error_html = (
        f'<div class="run-error">{_esc(payload.get("run_error"))}</div>'
        if payload.get("run_error")
        else ""
    )
    mermaid = build_mermaid_diagram(payload)
    mermaid_html = (
        f'<section id="mermaid"><h2>调用时序</h2><pre class="mermaid">{_esc(mermaid)}</pre></section>'
        if mermaid
        else ""
    )
    summary_html = f"""<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Test Report: {_esc(name)}</title>
<style>
:root {{ color-scheme: light dark; --bg: #f6f8fa; --fg: #1f2328; --card: #ffffff; --border: #d0d7de; --muted: #656d76; --pass: #1a7f37; --fail: #cf222e; --accent: #0969da; }}
@media (prefers-color-scheme: dark) {{ :root {{ --bg: #0d1117; --fg: #e6edf3; --card: #161b22; --border: #30363d; --muted: #8b949e; --pass: #3fb950; --fail: #f85149; --accent: #58a6ff; }} }}
* {{ box-sizing: border-box; }}
body {{ margin: 0; padding: 24px; background: var(--bg); color: var(--fg); font: 14px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }}
h1, h2, h3, h4 {{ margin: 0 0 12px; }}
section {{ background: var(--card); border: 1px solid var(--border); border-radius: 8px; padding: 16px; margin: 0 0 16px; }}
.meta {{ color: var(--muted); display: flex; flex-wrap: wrap; gap: 16px; }}
.cards {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(140px, 1fr)); gap: 12px; margin: 0 0 16px; }}
.card {{ background: var(--card); border: 1px solid var(--border); border-radius: 8px; padding: 12px; }}
.card .label {{ color: var(--muted); font-size: 12px; }}
.card .value {{ font-size: 22px; font-weight: 600; }}
.badge, .kind {{ display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 12px; border: 1px solid var(--border); }}
.badge.pass, .ok {{ color: var(--pass); }}
.badge.fail, .fail {{ color: var(--fail); }}
.badge.pass {{ border-color: var(--pass); }}
.badge.fail {{ border-color: var(--fail); }}
table {{ width: 100%; border-collapse: collapse; }}
th, td {{ border-bottom: 1px solid var(--border); padding: 8px; text-align: left; vertical-align: top; }}
th {{ position: sticky; top: 0; background: var(--card); z-index: 1; }}
td.num {{ text-align: right; white-space: nowrap; }}
td.url {{ word-break: break-all; min-width: 180px; }}
pre, code {{ font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12px; }}
pre {{ margin: 4px 0; padding: 8px; border-radius: 6px; background: rgba(127, 127, 127, .12); overflow: auto; max-height: 220px; white-space: pre-wrap; word-break: break-word; }}
pre.curl {{ background: rgba(9, 105, 218, .08); }}
.muted {{ color: var(--muted); }}
.filters {{ display: flex; flex-wrap: wrap; gap: 12px; align-items: end; margin: 0 0 12px; }}
.filters label {{ display: flex; flex-direction: column; gap: 4px; color: var(--muted); font-size: 12px; }}
.filters input, .filters select, .filters button {{ padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px; background: var(--card); color: var(--fg); }}
.failure-case {{ border-top: 1px solid var(--border); padding-top: 12px; margin-top: 12px; }}
.failure-case:first-of-type {{ border-top: 0; margin-top: 0; padding-top: 0; }}
.check-fail {{ border-left: 3px solid var(--fail); padding: 4px 0 4px 12px; margin: 12px 0; }}
.root-cause {{ color: var(--fail); }}
.kv {{ display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }}
table.compact th, table.compact td {{ padding: 4px 6px; font-size: 12px; }}
table.compact pre {{ max-height: 120px; }}
.run-error {{ color: var(--fail); font-weight: 600; margin-bottom: 12px; }}
tr.hidden {{ display: none; }}
</style>
</head>
<body>
<header>
  <h1>Test Report: {_esc(name)}</h1>
  <div class="meta">
    <span>Run ID: <code>{_esc(payload.get("run_id", ""))}</code></span>
    <span>Status: <span class="badge {status_class}">{_esc(status)}</span></span>
    <span>Started: {_esc(payload.get("started_at", ""))}</span>
    <span>Duration: {_esc(payload.get("duration_ms", 0))} ms</span>
  </div>
  {run_error_html}
</header>
<div class="cards">
  <div class="card"><div class="label">Cases</div><div class="value">{passed_cases}/{len(cases)} passed</div></div>
  <div class="card"><div class="label">Checks</div><div class="value">{len(checks) - len(failed_checks)}/{len(checks)} passed</div></div>
  <div class="card"><div class="label">Steps</div><div class="value">{len(records)}</div></div>
  <div class="card"><div class="label">Failed cases</div><div class="value">{len(failed_cases)}</div></div>
</div>
<section id="failures">
  <h2>Failures</h2>
  {_failures_html(cases, records)}
</section>
<section id="cases">
  <h2>Cases</h2>
  <table>
    <thead><tr><th>Case</th><th>Status</th><th>Duration (ms)</th><th>Checks</th><th>Trace ID</th><th>Error</th></tr></thead>
    <tbody>{_case_rows_html(cases)}</tbody>
  </table>
</section>
<section id="steps">
  <h2>Steps / Trace</h2>
  <div class="filters">
    <label>状态码<select id="filter-status">{status_options}</select></label>
    <label>接口<input id="filter-endpoint" type="text" placeholder="method 或 /api/..."></label>
    <label>最小耗时 (ms)<input id="filter-min-duration" type="number" min="0" step="1"></label>
    <label>最大耗时 (ms)<input id="filter-max-duration" type="number" min="0" step="1"></label>
    <label>类型<select id="filter-kind">{kind_options}</select></label>
    <button id="reset-filters" type="button">重置</button>
    <span id="visible-count" class="muted"></span>
  </div>
  <table id="steps-table">
    <thead><tr>
      <th>#</th><th>Case</th><th>Kind</th><th>Method</th><th>URL</th><th>Status</th>
      <th>Duration (ms)</th><th>Trace ID</th><th>OK</th>
      <th>Request</th><th>Response</th><th>State Diff</th><th>Detail</th>
    </tr></thead>
    <tbody>{_step_rows_html(records)}</tbody>
  </table>
</section>
{mermaid_html}
<script>
(function () {{
  var statusSelect = document.getElementById('filter-status');
  var endpointInput = document.getElementById('filter-endpoint');
  var minDurationInput = document.getElementById('filter-min-duration');
  var maxDurationInput = document.getElementById('filter-max-duration');
  var kindSelect = document.getElementById('filter-kind');
  var resetButton = document.getElementById('reset-filters');
  var visibleCount = document.getElementById('visible-count');
  var rows = Array.prototype.slice.call(document.querySelectorAll('#steps-table tbody tr'));
  function applyFilters() {{
    var statusValue = statusSelect.value;
    var endpointValue = endpointInput.value.trim().toLowerCase();
    var minValue = minDurationInput.value === '' ? null : parseFloat(minDurationInput.value);
    var maxValue = maxDurationInput.value === '' ? null : parseFloat(maxDurationInput.value);
    var kindValue = kindSelect.value;
    var shown = 0;
    rows.forEach(function (row) {{
      var rowStatus = row.getAttribute('data-status') || '';
      var rowEndpoint = row.getAttribute('data-endpoint') || '';
      var rowDuration = parseFloat(row.getAttribute('data-duration') || '0');
      var rowKind = row.getAttribute('data-kind') || '';
      var visible = true;
      if (statusValue !== '' && rowStatus !== statusValue) visible = false;
      if (endpointValue !== '' && rowEndpoint.indexOf(endpointValue) === -1) visible = false;
      if (minValue !== null && !(rowDuration >= minValue)) visible = false;
      if (maxValue !== null && !(rowDuration <= maxValue)) visible = false;
      if (kindValue !== '' && rowKind !== kindValue) visible = false;
      row.classList.toggle('hidden', !visible);
      if (visible) shown += 1;
    }});
    visibleCount.textContent = '显示 ' + shown + ' / ' + rows.length + ' 条';
  }}
  statusSelect.addEventListener('change', applyFilters);
  endpointInput.addEventListener('input', applyFilters);
  minDurationInput.addEventListener('input', applyFilters);
  maxDurationInput.addEventListener('input', applyFilters);
  kindSelect.addEventListener('change', applyFilters);
  resetButton.addEventListener('click', function () {{
    statusSelect.value = '';
    endpointInput.value = '';
    minDurationInput.value = '';
    maxDurationInput.value = '';
    kindSelect.value = '';
    applyFilters();
  }});
  applyFilters();
}})();
</script>
</body>
</html>
"""
    return summary_html
