#!/usr/bin/env python3
"""Aggregate AIM benchmark artifacts into one self-contained chart report.

输入：``--results-dir`` 下由 benchmark.py / fanout_bench.py / mixed_bench.py
通过 ``--output`` 导出的 JSON：

- ``scenario_<name>.json``：benchmark.py 六场景快照
- ``mixed_<群规模>_<并发>.json``：读写混合（游标模式）矩阵阶段
- ``fanoutbase_<群规模>_<并发>.json``：纯写扩散基线（mixed_bench 口径，服务端阈值调高）
- ``fanoutpure_<群规模>_<并发>.json``：纯写扩散基线（fanout_bench 口径）
- ``fanout_<群规模>_<并发>.json``：游标模式下的 fanout_bench 视角

输出：``test-artifacts/<run_id>/`` 下的 ``report.html``（内联 SVG，单文件自包含）、
``summary.md``、``trace.jsonl``。
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
import uuid
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from testsdk.charts import (  # noqa: E402
    donut_chart,
    grouped_bar_chart,
    horizontal_bar_chart,
    line_chart,
)

SCENARIO_TITLES = {
    "register": "批量注册",
    "login": "批量登录",
    "friend_chain": "好友链",
    "presence": "在线状态查询",
    "ws_message": "WS 消息",
    "mixed": "REST+WS 混合",
}

PERCENTILES = ("p50", "p90", "p95", "p99")


# ---------------------------------------------------------------------------
# 数据装载
# ---------------------------------------------------------------------------


def load_json(path: Path) -> Optional[Dict[str, Any]]:
    try:
        with path.open("r", encoding="utf-8") as handle:
            return json.load(handle)
    except (OSError, json.JSONDecodeError):
        return None


def load_scenarios(results_dir: Path) -> List[Dict[str, Any]]:
    scenarios: List[Dict[str, Any]] = []
    for path in sorted(results_dir.glob("scenario_*.json")):
        data = load_json(path)
        if not data:
            continue
        key = path.stem[len("scenario_") :]
        scenarios.append(
            {
                "key": key,
                "title": SCENARIO_TITLES.get(key, key),
                "metrics": data,
            }
        )
    return scenarios


def load_matrix(
    results_dir: Path, tag: str
) -> Dict[Tuple[int, int], Dict[str, Any]]:
    stages: Dict[Tuple[int, int], Dict[str, Any]] = {}
    for path in sorted(results_dir.glob(f"{tag}_*.json")):
        suffix = path.stem[len(tag) + 1 :]
        try:
            size_text, conc_text = suffix.split("_")
            key = (int(size_text), int(conc_text))
        except ValueError:
            continue
        data = load_json(path)
        if not data or not data.get("stages"):
            continue
        stages[key] = data["stages"][0]
    return stages


def latency(stage: Dict[str, Any], key: str, percentile: str) -> Optional[float]:
    block = stage.get(key)
    if isinstance(block, dict):
        value = block.get(percentile)
        if isinstance(value, (int, float)):
            return float(value)
    return None


def merge_histogram(
    stages: Dict[Tuple[int, int], Dict[str, Any]], key: str
) -> Dict[str, float]:
    merged: Dict[str, float] = {}
    for stage in stages.values():
        block = stage.get(key)
        if not isinstance(block, dict):
            continue
        for label, count in block.items():
            if isinstance(count, (int, float)):
                merged[label] = merged.get(label, 0.0) + float(count)
    return merged


# ---------------------------------------------------------------------------
# 图表构建
# ---------------------------------------------------------------------------


def chart_block(title: str, subtitle: str, svg: str) -> str:
    if not svg:
        return ""
    return (
        '<article class="chart-card">'
        f"<h3>{title}</h3>"
        f'<p class="muted chart-subtitle">{subtitle}</p>'
        f'<div class="chart-body">{svg}</div>'
        "</article>"
    )


def scenario_charts(scenarios: List[Dict[str, Any]]) -> List[str]:
    if not scenarios:
        return []
    labels = [item["title"] for item in scenarios]
    blocks: List[str] = []

    series = []
    for percentile in PERCENTILES:
        values = []
        for item in scenarios:
            metrics = item["metrics"].get("latency_ms") or {}
            value = metrics.get(percentile)
            values.append(float(value) if isinstance(value, (int, float)) else None)
        series.append({"name": percentile.upper(), "values": values})
    blocks.append(
        chart_block(
            "各场景延迟分位对比",
            "p50 / p90 / p95 / p99（毫秒）",
            grouped_bar_chart(labels, series, unit="ms", value_format="{:.0f}"),
        )
    )

    qps = []
    for item in scenarios:
        value = item["metrics"].get("avg_qps")
        qps.append(float(value) if isinstance(value, (int, float)) else None)
    blocks.append(
        chart_block(
            "各场景吞吐量",
            "平均 QPS（请求/秒）",
            grouped_bar_chart(
                labels,
                [{"name": "QPS", "values": qps}],
                unit="",
                value_format="{:.2f}",
                height=240,
            ),
        )
    )

    success = []
    errors = []
    for item in scenarios:
        metrics = item["metrics"]
        success.append(float(metrics.get("success") or 0))
        errors.append(float(metrics.get("errors") or 0))
    blocks.append(
        chart_block(
            "各场景成功 / 失败请求数",
            "成功与失败请求量对比",
            grouped_bar_chart(
                labels,
                [
                    {"name": "成功", "values": success},
                    {"name": "失败", "values": errors},
                ],
                unit="",
                value_format="{:.0f}",
                height=240,
            ),
        )
    )

    error_types: Dict[str, float] = {}
    for item in scenarios:
        for label, count in (item["metrics"].get("error_types") or {}).items():
            error_types[label] = error_types.get(label, 0.0) + float(count)
    if error_types:
        blocks.append(
            chart_block(
                "场景错误类型分布",
                "全部场景累计的错误类型计数",
                donut_chart(sorted(error_types.items()), unit=" 次"),
            )
        )
    return [block for block in blocks if block]


def matrix_charts(
    mixed: Dict[Tuple[int, int], Dict[str, Any]],
    base: Dict[Tuple[int, int], Dict[str, Any]],
    pure: Dict[Tuple[int, int], Dict[str, Any]],
    fanout: Dict[Tuple[int, int], Dict[str, Any]],
) -> List[str]:
    blocks: List[str] = []
    keys = sorted(set(mixed) & set(base))
    if not keys:
        return blocks
    labels = [f"{size}×{conc}" for size, conc in keys]

    for percentile, title in (("p95", "可见延迟 p95 对比"), ("p50", "可见延迟 p50 对比")):
        mixed_values = [latency(mixed[key], "visible_ms", percentile) for key in keys]
        base_values = [latency(base[key], "visible_ms", percentile) for key in keys]
        blocks.append(
            chart_block(
                title,
                "读写混合（游标模式）vs 纯写扩散基线，单位毫秒",
                grouped_bar_chart(
                    labels,
                    [
                        {"name": "读写混合", "values": mixed_values},
                        {"name": "纯写扩散", "values": base_values},
                    ],
                    unit="ms",
                    value_format="{:.0f}",
                    height=300,
                ),
            )
        )

    mixed_frames = []
    base_frames = []
    for key in keys:
        mixed_frames.append(_number(mixed[key], "push_per_s"))
        base_frames.append(_number(base[key], "push_per_s"))
    blocks.append(
        chart_block(
            "推送帧吞吐对比",
            "每秒推送帧数（读写混合 vs 纯写扩散）",
            grouped_bar_chart(
                labels,
                [
                    {"name": "读写混合", "values": mixed_frames},
                    {"name": "纯写扩散", "values": base_frames},
                ],
                unit="",
                value_format="{:.0f}",
                height=280,
            ),
        )
    )

    ratio = []
    for key in keys:
        base_p95 = latency(base[key], "visible_ms", "p95")
        mixed_p95 = latency(mixed[key], "visible_ms", "p95")
        if base_p95 and mixed_p95:
            ratio.append((f"{key[0]}×{key[1]}", mixed_p95 / base_p95))
    if ratio:
        blocks.append(
            chart_block(
                "可见延迟劣化倍数",
                "读写混合可见 p95 ÷ 纯写扩散可见 p95（1.0 表示无差异）",
                horizontal_bar_chart(
                    ratio, unit="×", value_format="{:.2f}", row_height=24
                ),
            )
        )

    pull_items = []
    for key in keys:
        value = _number(mixed[key], "pull_per_member_msg")
        if value is not None:
            pull_items.append((f"{key[0]}×{key[1]}", value))
    if pull_items:
        blocks.append(
            chart_block(
                "时间线拉取次数 / 成员·消息",
                "读写混合模式下每个成员每条消息触发的拉取次数（越小说明合并越好）",
                horizontal_bar_chart(
                    pull_items, unit=" 次", value_format="{:.3f}", row_height=24
                ),
            )
        )

    visible_hist = merge_histogram(mixed, "visible_histogram")
    if visible_hist:
        blocks.append(
            chart_block(
                "可见时延分布（读写混合，全部阶段合并）",
                "消息在时间线上可见的延迟分布",
                horizontal_bar_chart(
                    sorted(visible_hist.items()),
                    unit=" 次",
                    value_format="{:.0f}",
                    row_height=24,
                ),
            )
        )

    pure_hist = merge_histogram(pure, "latency_histogram")
    if pure_hist:
        blocks.append(
            chart_block(
                "投递时延分布（纯写扩散基线，全部阶段合并）",
                "消息投递到端的延迟分布",
                horizontal_bar_chart(
                    sorted(pure_hist.items()),
                    unit=" 次",
                    value_format="{:.0f}",
                    row_height=24,
                ),
            )
        )

    if pure:
        pure_keys = sorted(pure)
        pure_labels = [f"{size}×{conc}" for size, conc in pure_keys]
        pure_p95 = [latency(pure[key], "latency_ms", "p95") for key in pure_keys]
        pure_p50 = [latency(pure[key], "latency_ms", "p50") for key in pure_keys]
        blocks.append(
            chart_block(
                "纯写扩散基线投递延迟",
                "fanout_bench 口径：投递 p50 / p95（毫秒）",
                grouped_bar_chart(
                    pure_labels,
                    [
                        {"name": "P50", "values": pure_p50},
                        {"name": "P95", "values": pure_p95},
                    ],
                    unit="ms",
                    value_format="{:.0f}",
                    height=280,
                ),
            )
        )

        deliveries = [_number(pure[key], "deliveries_per_s") for key in pure_keys]
        blocks.append(
            chart_block(
                "纯写扩散基线投递吞吐",
                "每秒投递帧数",
                grouped_bar_chart(
                    pure_labels,
                    [{"name": "投递/s", "values": deliveries}],
                    unit="",
                    value_format="{:.0f}",
                    height=240,
                ),
            )
        )

        for conc in sorted({key[1] for key in pure_keys}):
            points = []
            for size in sorted({key[0] for key in pure_keys}):
                stage = pure.get((size, conc))
                if not stage:
                    continue
                value = latency(stage, "latency_ms", "p95")
                if value is not None:
                    points.append((f"群{size}", value))
            if len(points) >= 2:
                blocks.append(
                    chart_block(
                        f"纯写扩散：并发 {conc} 下投递 p95 随群规模变化",
                        "毫秒",
                        line_chart(points, unit="ms", value_format="{:.0f}"),
                    )
                )

    if mixed:
        for conc in sorted({key[1] for key in mixed}):
            points = []
            for size in sorted({key[0] for key in mixed}):
                stage = mixed.get((size, conc))
                if not stage:
                    continue
                value = latency(stage, "visible_ms", "p95")
                if value is not None:
                    points.append((f"群{size}", value))
            if len(points) >= 2:
                blocks.append(
                    chart_block(
                        f"读写混合：并发 {conc} 下可见 p95 随群规模变化",
                        "毫秒",
                        line_chart(points, unit="ms", value_format="{:.0f}"),
                    )
                )

    if fanout:
        zero = []
        for key in sorted(fanout):
            stage = fanout[key]
            ratio_value = _number(stage, "delivery_ratio")
            if ratio_value is not None and ratio_value < 1:
                zero.append((f"{key[0]}×{key[1]}", ratio_value * 100))
        if zero:
            blocks.append(
                chart_block(
                    "游标模式下的正文送达率（fanout_bench 视角）",
                    "服务端阈值 50 时群 ≥50 只推游标帧，正文送达率为 0（预期行为）",
                    horizontal_bar_chart(
                        zero, unit=" %", value_format="{:.0f}", row_height=24
                    ),
                )
            )
    return [block for block in blocks if block]


def _number(stage: Dict[str, Any], key: str) -> Optional[float]:
    value = stage.get(key)
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        return float(value)
    return None


# ---------------------------------------------------------------------------
# 表格与输出
# ---------------------------------------------------------------------------
def markdown_table_to_html(markdown: str) -> str:
    """Render a GitHub-style markdown table as an HTML table."""

    rows = [row for row in markdown.strip().split("\n") if row.strip()]
    if not rows:
        return ""
    header_cells = [cell.strip() for cell in rows[0].strip().strip("|").split("|")]
    body_rows = rows[2:] if len(rows) > 1 else []
    parts = ["<table><tr>"]
    parts.extend(f"<th>{cell}</th>" for cell in header_cells)
    parts.append("</tr>")
    for row in body_rows:
        cells = [cell.strip() for cell in row.strip().strip("|").split("|")]
        parts.append("<tr>")
        parts.extend(f"<td>{cell}</td>" for cell in cells)
        parts.append("</tr>")
    parts.append("</table>")
    return "".join(parts)

def scenario_table(scenarios: List[Dict[str, Any]]) -> str:
    lines = [
        "| 场景 | 请求数 | 成功 | 失败 | 错误率 | QPS | p50 | p95 | p99 | max |",
        "|------|-------:|-----:|-----:|-------:|----:|----:|----:|----:|----:|",
    ]
    for item in scenarios:
        metrics = item["metrics"]
        latency_ms = metrics.get("latency_ms") or {}

        def num(value: Any, digits: int = 0) -> str:
            if not isinstance(value, (int, float)):
                return "-"
            return f"{value:.{digits}f}"

        lines.append(
            "| {title} | {total} | {ok} | {err} | {rate} | {qps} | {p50} | {p95} | {p99} | {mx} |".format(
                title=item["title"],
                total=num(metrics.get("total_requests")),
                ok=num(metrics.get("success")),
                err=num(metrics.get("errors")),
                rate=num((metrics.get("error_rate") or 0) * 100, 2) + "%",
                qps=num(metrics.get("avg_qps"), 2),
                p50=num(latency_ms.get("p50"), 1),
                p95=num(latency_ms.get("p95"), 1),
                p99=num(latency_ms.get("p99"), 1),
                mx=num(latency_ms.get("max"), 1),
            )
        )
    return "\n".join(lines)


def matrix_table(
    mixed: Dict[Tuple[int, int], Dict[str, Any]],
    base: Dict[Tuple[int, int], Dict[str, Any]],
) -> str:
    lines = [
        "| 群规模 | 并发 | 写扩散可见 p50/p95 | 读写混合可见 p50/p95 | 可见率 | 写扩散帧/s | 混合帧/s | 吞吐变化 | 拉取/成员·条 |",
        "|--------|------|--------------------|---------------------|--------|------------|----------:|----------|---------------|",
    ]
    for key in sorted(set(mixed) & set(base)):
        mstage, bstage = mixed[key], base[key]
        m_p50 = latency(mstage, "visible_ms", "p50") or 0
        m_p95 = latency(mstage, "visible_ms", "p95") or 0
        b_p50 = latency(bstage, "visible_ms", "p50") or 0
        b_p95 = latency(bstage, "visible_ms", "p95") or 0
        m_frames = _number(mstage, "push_per_s") or 0
        b_frames = _number(bstage, "push_per_s") or 0
        change = f"{(m_frames / b_frames - 1) * 100:+.1f}%" if b_frames else "-"
        pull = _number(mstage, "pull_per_member_msg")
        lines.append(
            "| {size} | {conc} | {bp50:.0f}ms / {bp95:.0f}ms | {mp50:.0f}ms / {mp95:.0f}ms | {vis:.0f}% | {bf:,.0f} | {mf:,.0f} | {chg} | {pull} |".format(
                size=key[0],
                conc=key[1],
                bp50=b_p50,
                bp95=b_p95,
                mp50=m_p50,
                mp95=m_p95,
                vis=(_number(mstage, "visible_ratio") or 0) * 100,
                bf=b_frames,
                mf=m_frames,
                chg=change,
                pull=f"{pull:.3f}" if pull is not None else "-",
            )
        )
    return "\n".join(lines)


HTML_TEMPLATE = """<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{title}</title>
<style>
  :root {{
    --fg: #16181d; --muted: #6b7280; --border: #e5e7eb;
    --bg: #f7f8fa; --card: #ffffff; --accent: #2563eb;
  }}
  * {{ box-sizing: border-box; }}
  body {{ margin: 0; padding: 24px; background: var(--bg); color: var(--fg);
    font-family: -apple-system, "PingFang SC", "Microsoft YaHei", system-ui, sans-serif; }}
  h1 {{ font-size: 20px; margin: 0 0 4px; }}
  h2 {{ font-size: 16px; margin: 28px 0 12px; }}
  h3 {{ font-size: 14px; margin: 0 0 4px; }}
  .muted {{ color: var(--muted); font-size: 12px; margin: 0 0 8px; }}
  .meta {{ color: var(--muted); font-size: 12px; margin-bottom: 16px; }}
  .charts {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(460px, 1fr)); gap: 16px; }}
  .chart-card {{ background: var(--card); border: 1px solid var(--border); border-radius: 10px; padding: 14px 16px; }}
  .chart-body svg {{ width: 100%; height: auto; display: block; }}
  table {{ border-collapse: collapse; width: 100%; background: var(--card);
    border: 1px solid var(--border); border-radius: 10px; overflow: hidden; font-size: 12px; }}
  th, td {{ border-bottom: 1px solid var(--border); padding: 6px 10px; text-align: right; white-space: nowrap; }}
  th:first-child, td:first-child, th:nth-child(2), td:nth-child(2) {{ text-align: left; }}
  th {{ background: #f0f2f5; font-weight: 600; }}
  pre {{ background: var(--card); border: 1px solid var(--border); border-radius: 10px;
    padding: 12px; overflow-x: auto; font-size: 12px; }}
  @media (max-width: 640px) {{ .charts {{ grid-template-columns: 1fr; }} }}
</style>
</head>
<body>
<h1>{title}</h1>
<div class="meta">生成时间 {generated} · run_id {run_id} · 数据源 {source}</div>
{body}
</body>
</html>
"""


def main() -> None:
    parser = argparse.ArgumentParser(description="AIM 压测结果图表汇总报告")
    parser.add_argument("--results-dir", default="/tmp/aim_bench/results")
    parser.add_argument("--artifacts-root", default="test-artifacts")
    parser.add_argument("--title", default="AIM 第四轮完整压测 · 图表汇总")
    parser.add_argument("--source", default="benchmark.py / fanout_bench.py / mixed_bench.py")
    args = parser.parse_args()

    results_dir = Path(args.results_dir)
    if not results_dir.is_dir():
        print(f"x 结果目录不存在: {results_dir}")
        return

    scenarios = load_scenarios(results_dir)
    mixed = load_matrix(results_dir, "mixed")
    base = load_matrix(results_dir, "fanoutbase")
    pure = load_matrix(results_dir, "fanoutpure")
    fanout = load_matrix(results_dir, "fanout")

    blocks: List[str] = []
    if scenarios:
        blocks.append("<h2>一、场景压测</h2>")
        blocks.append("<div class=\"charts\">" + "".join(scenario_charts(scenarios)) + "</div>")
        blocks.append("<h2>场景明细</h2>")
        blocks.append(markdown_table_to_html(scenario_table(scenarios)))
    if mixed and base:
        blocks.append("<h2>二、群规模矩阵 A/B（读写混合 vs 纯写扩散）</h2>")
        blocks.append(
            '<div class="charts">'
            + "".join(matrix_charts(mixed, base, pure, fanout))
            + "</div>"
        )
        blocks.append("<h2>矩阵明细</h2>")
        blocks.append(markdown_table_to_html(matrix_table(mixed, base)))

    run_id = f"{time.strftime('%Y%m%d-%H%M%S')}-{uuid.uuid4().hex[:8]}"
    out_dir = Path(args.artifacts_root) / run_id
    out_dir.mkdir(parents=True, exist_ok=True)

    html = HTML_TEMPLATE.format(
        title=args.title,
        generated=time.strftime("%Y-%m-%d %H:%M:%S"),
        run_id=run_id,
        source=f"{args.source} @ {results_dir}",
        body="\n".join(blocks),
    )
    (out_dir / "report.html").write_text(html, encoding="utf-8")

    summary_lines = [
        f"# {args.title}",
        "",
        f"- Run ID: `{run_id}`",
        f"- 数据源: `{results_dir}`",
        f"- 生成时间: {time.strftime('%Y-%m-%d %H:%M:%S')}",
        "",
    ]
    if scenarios:
        summary_lines += ["## 场景压测", "", scenario_table(scenarios), ""]
    if mixed and base:
        summary_lines += ["## 群规模矩阵 A/B", "", matrix_table(mixed, base), ""]
    (out_dir / "summary.md").write_text("\n".join(summary_lines), encoding="utf-8")

    records: List[Dict[str, Any]] = []
    for item in scenarios:
        records.append(
            {
                "kind": "bench",
                "name": item["key"],
                "status": 200,
                "request_summary": {"scenario": item["key"]},
                "response_summary": item["metrics"],
            }
        )
    for tag, stages in (
        ("mixed", mixed),
        ("fanoutbase", base),
        ("fanoutpure", pure),
        ("fanout", fanout),
    ):
        for key, stage in sorted(stages.items()):
            records.append(
                {
                    "kind": "bench",
                    "name": f"{tag}:{key[0]}x{key[1]}",
                    "status": 200,
                    "request_summary": {
                        "tag": tag,
                        "group_size": key[0],
                        "senders": key[1],
                    },
                    "response_summary": stage,
                }
            )
    with (out_dir / "trace.jsonl").open("w", encoding="utf-8") as handle:
        for record in records:
            handle.write(json.dumps(record, ensure_ascii=False) + "\n")

    print(f"报告已生成: {out_dir}")
    print(f"  report.html  {len(html)} bytes")
    print(f"  summary.md   {len(summary_lines)} 行")
    print(f"  trace.jsonl  {len(records)} 条记录")


if __name__ == "__main__":
    main()
