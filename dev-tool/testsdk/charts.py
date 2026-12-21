"""Statistical charts for the AIM test SDK HTML report.

Charts are rendered as inline SVG so ``report.html`` stays a single
self-contained file that works offline (no CDN, no JavaScript chart lib).

The module exposes two layers:

* low level SVG builders (``grouped_bar_chart``, ``horizontal_bar_chart``,
  ``line_chart``, ``donut_chart``)
* a high level extractor (:func:`build_charts`) that turns a report payload
  (e2e run records or benchmark stages) into ready-to-render chart dicts.
"""

from __future__ import annotations

from collections import Counter, defaultdict
from typing import Any, Dict, Iterable, List, Optional, Sequence, Tuple
from urllib.parse import urlsplit

__all__ = [
    "build_charts",
    "grouped_bar_chart",
    "horizontal_bar_chart",
    "line_chart",
    "donut_chart",
]

SERIES_COLORS = [
    "var(--accent)",
    "var(--pass)",
    "#d29922",
    "#a371f7",
    "#db6d28",
    "#1f883d",
    "#0969da",
    "#cf222e",
]

LATENCY_BUCKETS: List[Tuple[float, float, str]] = [
    (0, 5, "<5ms"),
    (5, 10, "5-10ms"),
    (10, 25, "10-25ms"),
    (25, 50, "25-50ms"),
    (50, 100, "50-100ms"),
    (100, 250, "100-250ms"),
    (250, 500, "250-500ms"),
    (500, 1000, "0.5-1s"),
    (1000, 5000, "1-5s"),
    (5000, float("inf"), ">5s"),
]

PERCENTILES = ("p50", "p90", "p95", "p99")


# --------------------------------------------------------------------------
# helpers
# --------------------------------------------------------------------------


def _esc(value: Any) -> str:
    text = "" if value is None else str(value)
    return (
        text.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
    )


def _fmt(value: Optional[float], spec: str = "{:.1f}") -> str:
    if value is None:
        return "-"
    try:
        return spec.format(float(value))
    except (TypeError, ValueError):
        return str(value)


def _short(text: Any, limit: int = 22) -> str:
    value = " ".join(str(text or "").split())
    if len(value) <= limit:
        return value
    return value[: limit - 1] + "…"


def _nice_max(value: float) -> float:
    if value <= 0:
        return 1.0
    magnitude = 10 ** (len(str(int(value))) - 1)
    for factor in (1, 2, 2.5, 5, 10):
        candidate = magnitude * factor
        if candidate >= value:
            return float(candidate)
    return float(magnitude * 10)


def _svg_open(width: int, height: int, title: str) -> List[str]:
    return [
        f'<svg viewBox="0 0 {width} {height}" width="100%" height="{height}" '
        f'preserveAspectRatio="xMidYMid meet" role="img" '
        f'style="max-width:100%;height:auto;display:block">',
        f"<title>{_esc(title)}</title>",
    ]


def _legend(series: Sequence[Dict[str, Any]], x: int, y: int) -> List[str]:
    parts = []
    for index, item in enumerate(series):
        color = item.get("color") or SERIES_COLORS[index % len(SERIES_COLORS)]
        offset_x = x + index * 150
        parts.append(
            f'<rect x="{offset_x}" y="{y - 9}" width="12" height="12" rx="3" '
            f'fill="{color}"></rect>'
            f'<text x="{offset_x + 18}" y="{y + 1}" font-size="12" '
            f'fill="var(--muted)">{_esc(item.get("name"))}</text>'
        )
    return parts


# --------------------------------------------------------------------------
# low level chart builders
# --------------------------------------------------------------------------


def grouped_bar_chart(
    categories: Sequence[str],
    series: Sequence[Dict[str, Any]],
    *,
    unit: str = "",
    value_format: str = "{:.1f}",
    width: int = 760,
    height: int = 280,
    value_labels: bool = True,
) -> str:
    """Vertical grouped bar chart.

    ``series`` is a list of ``{"name": str, "values": [...]}`` dicts, one value
    per category (``None`` renders as a gap).
    """

    if not categories or not series:
        return ""
    count = len(categories)
    left, right, top, bottom = 66, 18, 16, 58
    plot_w = width - left - right
    plot_h = height - top - bottom
    values = [
        float(value)
        for item in series
        for value in item.get("values", [])
        if value is not None
    ]
    max_value = _nice_max(max(values) if values else 1.0)
    group_w = plot_w / count
    bar_gap = 4
    inner_w = max(6.0, group_w * 0.72 - bar_gap * (len(series) - 1))
    bar_w = inner_w / max(1, len(series))

    parts = _svg_open(width, height, "分组柱状图")
    parts.append(
        f'<rect x="0" y="0" width="{width}" height="{height}" fill="none"></rect>'
    )
    # grid + y axis
    ticks = 4
    for step in range(ticks + 1):
        value = max_value * step / ticks
        y = top + plot_h - plot_h * step / ticks
        opacity = "" if step else ' opacity="0.9"'
        parts.append(
            f'<line x1="{left}" y1="{y:.1f}" x2="{left + plot_w}" y2="{y:.1f}" '
            f'stroke="var(--border)" stroke-width="1"{opacity}></line>'
        )
        parts.append(
            f'<text x="{left - 8}" y="{y + 4:.1f}" font-size="11" text-anchor="end" '
            f'fill="var(--muted)">{_esc(_fmt(value, value_format))}</text>'
        )
    for index, category in enumerate(categories):
        group_x = left + group_w * index
        bar_x = group_x + (group_w - inner_w) / 2
        for series_index, item in enumerate(series):
            series_values = item.get("values", [])
            value = (
                series_values[index]
                if index < len(series_values)
                else None
            )
            if value is None:
                continue
            bar_h = plot_h * float(value) / max_value
            x = bar_x + series_index * (bar_w + bar_gap)
            y = top + plot_h - bar_h
            color = item.get("color") or SERIES_COLORS[
                series_index % len(SERIES_COLORS)
            ]
            parts.append(
                f'<rect x="{x:.1f}" y="{y:.1f}" width="{bar_w:.1f}" '
                f'height="{max(0.0, bar_h):.1f}" rx="3" fill="{color}" '
                f'opacity="0.9"><title>{_esc(category)} / {_esc(item.get("name"))}: '
                f'{_esc(_fmt(value, value_format))}{_esc(unit)}</title></rect>'
            )
            if value_labels and bar_w >= 26:
                parts.append(
                    f'<text x="{x + bar_w / 2:.1f}" y="{y - 4:.1f}" font-size="10" '
                    f'text-anchor="middle" fill="var(--muted)">'
                    f'{_esc(_fmt(value, value_format))}</text>'
                )
        label = _short(category, 20)
        parts.append(
            f'<text x="{group_x + group_w / 2:.1f}" y="{top + plot_h + 16}" '
            f'font-size="11" text-anchor="middle" fill="var(--muted)">'
            f"{_esc(label)}</text>"
        )
    parts.extend(_legend(series, left, height - 14))
    parts.append("</svg>")
    return "".join(parts)


def horizontal_bar_chart(
    items: Sequence[Tuple[str, float]],
    *,
    unit: str = "",
    value_format: str = "{:.0f}",
    width: int = 760,
    row_height: int = 26,
    color: str = "var(--accent)",
) -> str:
    """Horizontal bar chart, ideal for long labels (status codes, errors)."""

    items = [(str(label), float(value)) for label, value in items if value is not None]
    if not items:
        return ""
    height = row_height * len(items) + 26
    label_w = min(240, max(90, 8 * max(len(label) for label, _ in items) + 12))
    right, top = 70, 10
    plot_w = width - label_w - right
    max_value = _nice_max(max(value for _, value in items) or 1.0)

    parts = _svg_open(width, height, "横向柱状图")
    for index, (label, value) in enumerate(items):
        y = top + index * row_height
        bar_h = max(6.0, row_height * 0.6)
        bar_y = y + (row_height - bar_h) / 2
        bar_w = plot_w * value / max_value
        parts.append(
            f'<text x="{label_w - 10}" y="{bar_y + bar_h / 2 + 4:.1f}" font-size="12" '
            f'text-anchor="end" fill="var(--fg)">{_esc(_short(label, 30))}</text>'
        )
        parts.append(
            f'<rect x="{label_w}" y="{bar_y:.1f}" width="{max(1.0, bar_w):.1f}" '
            f'height="{bar_h:.1f}" rx="3" fill="{color}" opacity="0.9">'
            f"<title>{_esc(label)}: {_esc(_fmt(value, value_format))}"
            f"{_esc(unit)}</title></rect>"
        )
        parts.append(
            f'<text x="{label_w + max(1.0, bar_w) + 6:.1f}" '
            f'y="{bar_y + bar_h / 2 + 4:.1f}" font-size="11" fill="var(--muted)">'
            f"{_esc(_fmt(value, value_format))}{_esc(unit)}</text>"
        )
    parts.append("</svg>")
    return "".join(parts)


def line_chart(
    points: Sequence[Tuple[str, float]],
    *,
    unit: str = "",
    value_format: str = "{:.1f}",
    width: int = 760,
    height: int = 260,
    color: str = "var(--accent)",
) -> str:
    """Line chart over an ordered series (e.g. per-step latency timeline)."""

    points = [(str(label), float(value)) for label, value in points if value is not None]
    if not points:
        return ""
    left, right, top, bottom = 66, 18, 16, 44
    plot_w = width - left - right
    plot_h = height - top - bottom
    max_value = _nice_max(max(value for _, value in points) or 1.0)
    count = len(points)

    parts = _svg_open(width, height, "折线图")
    for step in range(5):
        value = max_value * step / 4
        y = top + plot_h - plot_h * step / 4
        parts.append(
            f'<line x1="{left}" y1="{y:.1f}" x2="{left + plot_w}" y2="{y:.1f}" '
            f'stroke="var(--border)" stroke-width="1"></line>'
        )
        parts.append(
            f'<text x="{left - 8}" y="{y + 4:.1f}" font-size="11" text-anchor="end" '
            f'fill="var(--muted)">{_esc(_fmt(value, value_format))}</text>'
        )

    def x_of(index: int) -> float:
        if count == 1:
            return left + plot_w / 2
        return left + plot_w * index / (count - 1)

    def y_of(value: float) -> float:
        return top + plot_h - plot_h * value / max_value

    coords = [(x_of(index), y_of(value)) for index, (_, value) in enumerate(points)]
    area = " ".join(f"{x:.1f},{y:.1f}" for x, y in coords)
    parts.append(
        f'<polygon points="{left},{top + plot_h} {area} {left + plot_w},{top + plot_h}" '
        f'fill="{color}" opacity="0.08"></polygon>'
    )
    parts.append(
        f'<polyline points="{area}" fill="none" stroke="{color}" stroke-width="2" '
        f'stroke-linejoin="round"></polyline>'
    )
    if count <= 80:
        for index, (label, value) in enumerate(points):
            x, y = coords[index]
            parts.append(
                f'<circle cx="{x:.1f}" cy="{y:.1f}" r="2.6" fill="{color}">'
                f"<title>{_esc(label)}: {_esc(_fmt(value, value_format))}"
                f"{_esc(unit)}</title></circle>"
            )
    label_step = max(1, count // 12)
    for index, (label, _value) in enumerate(points):
        if index % label_step and index != count - 1:
            continue
        parts.append(
            f'<text x="{coords[index][0]:.1f}" y="{top + plot_h + 16}" font-size="10" '
            f'text-anchor="middle" fill="var(--muted)">{_esc(_short(label, 12))}</text>'
        )
    parts.append("</svg>")
    return "".join(parts)


def donut_chart(
    items: Sequence[Tuple[str, float]],
    *,
    unit: str = "",
    value_format: str = "{:.0f}",
    width: int = 760,
    height: int = 250,
) -> str:
    """Donut chart for a small number of categories (error types)."""

    items = [(str(label), float(value)) for label, value in items if value and value > 0]
    if not items:
        return ""
    total = sum(value for _, value in items)
    radius = min(height - 30, 90) / 2
    cx = 40 + radius
    cy = height / 2
    thickness = max(14.0, radius * 0.45)

    parts = _svg_open(width, height, "环形图")
    start = -90.0
    for index, (label, value) in enumerate(items):
        sweep = 360.0 * value / total
        end = start + sweep
        color = SERIES_COLORS[index % len(SERIES_COLORS)]
        parts.append(
            f'<path d="{_arc_path(cx, cy, radius, start, end)}" fill="none" '
            f'stroke="{color}" stroke-width="{thickness:.1f}">'
            f"<title>{_esc(label)}: {_esc(_fmt(value, value_format))}"
            f"{_esc(unit)} ({value / total * 100:.1f}%)</title></path>"
        )
        start = end
    parts.append(
        f'<text x="{cx:.1f}" y="{cy - 2:.1f}" font-size="18" font-weight="600" '
        f'text-anchor="middle" fill="var(--fg)">{_esc(_fmt(total, value_format))}</text>'
    )
    parts.append(
        f'<text x="{cx:.1f}" y="{cy + 16:.1f}" font-size="11" text-anchor="middle" '
        f'fill="var(--muted)">总计{_esc(unit)}</text>'
    )
    legend_x = cx + radius + 40
    legend_y = cy - (len(items) * 18) / 2
    for index, (label, value) in enumerate(items):
        color = SERIES_COLORS[index % len(SERIES_COLORS)]
        y = legend_y + index * 18
        parts.append(
            f'<rect x="{legend_x}" y="{y - 9}" width="12" height="12" rx="3" '
            f'fill="{color}"></rect>'
            f'<text x="{legend_x + 18}" y="{y + 1}" font-size="12" fill="var(--fg)">'
            f"{_esc(_short(label, 26))}</text>"
            f'<text x="{legend_x + 190}" y="{y + 1}" font-size="12" '
            f'fill="var(--muted)">{_esc(_fmt(value, value_format))}'
            f" ({value / total * 100:.1f}%)</text>"
        )
    parts.append("</svg>")
    return "".join(parts)


def _arc_path(cx: float, cy: float, radius: float, start: float, end: float) -> str:
    if end - start >= 359.99:
        end = start + 359.99
    x1 = cx + radius * _cos(start)
    y1 = cy + radius * _sin(start)
    x2 = cx + radius * _cos(end)
    y2 = cy + radius * _sin(end)
    large = 1 if end - start > 180 else 0
    return (
        f"M {x1:.2f} {y1:.2f} A {radius:.2f} {radius:.2f} 0 {large} 1 "
        f"{x2:.2f} {y2:.2f}"
    )


def _cos(degrees: float) -> float:
    import math

    return math.cos(math.radians(degrees))


def _sin(degrees: float) -> float:
    import math

    return math.sin(math.radians(degrees))


# --------------------------------------------------------------------------
# payload extraction
# --------------------------------------------------------------------------


def _first_number(
    metrics: Dict[str, Any], keys: Iterable[str]
) -> Optional[float]:
    for key in keys:
        value = metrics.get(key)
        if isinstance(value, (int, float)) and not isinstance(value, bool):
            return float(value)
    return None


def _sum_numbers(
    metrics: Dict[str, Any], keys: Iterable[str]
) -> Optional[float]:
    total = 0.0
    found = False
    for key in keys:
        value = metrics.get(key)
        if isinstance(value, (int, float)) and not isinstance(value, bool):
            total += float(value)
            found = True
    return total if found else None


def _latency_dict(metrics: Dict[str, Any]) -> Tuple[str, Dict[str, float]]:
    for key in ("latency_ms", "visible_ms", "fanout_ms", "push_ms", "pull_ms"):
        value = metrics.get(key)
        if isinstance(value, dict) and value:
            numbers = {
                str(k): float(v)
                for k, v in value.items()
                if isinstance(v, (int, float)) and not isinstance(v, bool)
            }
            if numbers:
                return key, numbers
    return "", {}


def _throughput(metrics: Dict[str, Any]) -> Tuple[str, Optional[float]]:
    for key, label in (
        ("avg_qps", "QPS"),
        ("msg_per_s", "msg/s"),
        ("deliveries_per_s", "deliveries/s"),
        ("visible_per_s", "visible/s"),
        ("visible_per_send_s", "visible/send/s"),
        ("push_per_s", "push/s"),
    ):
        value = metrics.get(key)
        if isinstance(value, (int, float)) and not isinstance(value, bool):
            return label, float(value)
    return "", None


def _error_types(metrics: Dict[str, Any]) -> Dict[str, float]:
    for key in ("error_types", "ack_error_types", "pull_errors", "errors_by_type"):
        value = metrics.get(key)
        if isinstance(value, dict) and value:
            return {
                str(k): float(v)
                for k, v in value.items()
                if isinstance(v, (int, float)) and not isinstance(v, bool)
            }
    return {}


def _stage_records(payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    stages: List[Dict[str, Any]] = []
    for record in payload.get("records", []) or []:
        if record.get("kind") != "bench":
            continue
        metrics = record.get("response_summary")
        if not isinstance(metrics, dict):
            continue
        metadata = record.get("request_summary")
        stages.append(
            {
                "name": str(
                    record.get("case") or record.get("name") or "stage"
                ),
                "metrics": metrics,
                "metadata": metadata if isinstance(metadata, dict) else {},
            }
        )
    return stages


def histogram_counts(values_ms: Sequence[float]) -> Dict[str, int]:
    """Bucket latency samples (milliseconds) into the canonical buckets."""

    counts: Dict[str, int] = {label: 0 for _low, _high, label in LATENCY_BUCKETS}
    for value in values_ms:
        for low, high, label in LATENCY_BUCKETS:
            if low <= value < high:
                counts[label] += 1
                break
    return counts


HISTOGRAM_TITLES = {
    "latency": ("投递延迟分布", "所有阶段的请求延迟分布"),
    "delivery": ("投递延迟分布", "消息投递到端的延迟分布"),
    "visible": ("可见时延分布", "消息在时间线上可见的延迟分布"),
    "push": ("推送时延分布", "WebSocket 推送帧到达延迟分布"),
    "pull": ("拉取时延分布", "时间线拉取请求延迟分布"),
    "fanout": ("扩散时延分布", "写扩散到全部成员的延迟分布"),
}


def _histogram_families(stages: Sequence[Dict[str, Any]]) -> List[Dict[str, Any]]:
    """Aggregate ``*_histogram`` counters stored in stage metrics."""

    families: Dict[str, Counter] = {}
    for stage in stages:
        metrics = stage["metrics"]
        for key, value in metrics.items():
            if not isinstance(value, dict) or not value:
                continue
            if "histogram" not in key and not key.endswith("_hist"):
                continue
            family = key.replace("_histogram", "").replace("_hist", "")
            counts = {
                str(k): float(v)
                for k, v in value.items()
                if isinstance(v, (int, float)) and not isinstance(v, bool)
            }
            if not counts:
                continue
            bucket = families.setdefault(family, Counter())
            for label, count in counts.items():
                bucket[label] += count
    result: List[Dict[str, Any]] = []
    for family, counter in families.items():
        ordered = [
            (label, counter.get(label, 0))
            for _low, _high, label in LATENCY_BUCKETS
            if counter.get(label, 0)
        ]
        if not ordered:
            ordered = sorted(counter.items(), key=lambda item: -item[1])
        title, subtitle = HISTOGRAM_TITLES.get(
            family, (f"{family} 延迟分布", "延迟分布统计")
        )
        result.append(
            {
                "family": family,
                "title": title,
                "subtitle": subtitle,
                "items": ordered,
                "total": sum(counter.values()),
            }
        )
    return result


def _call_records(payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    return [
        record
        for record in payload.get("records", []) or []
        if record.get("kind") in ("http", "ws")
        and record.get("method") != "WS_DISCONNECT"
    ]


def _endpoint_of(record: Dict[str, Any]) -> str:
    url = str(record.get("url") or "")
    path = urlsplit(url).path if "://" in url else url
    return f"{record.get('method') or ''} {path}".strip()


def _histogram(values: Sequence[float]) -> List[Tuple[str, float]]:
    counts = [0.0] * len(LATENCY_BUCKETS)
    for value in values:
        for index, (low, high, _label) in enumerate(LATENCY_BUCKETS):
            if low <= value < high:
                counts[index] += 1
                break
    return [
        (label, counts[index])
        for index, (_low, _high, label) in enumerate(LATENCY_BUCKETS)
        if counts[index]
    ]


def _chart(chart_id: str, title: str, subtitle: str, svg: str) -> Dict[str, Any]:
    return {
        "id": chart_id,
        "title": title,
        "subtitle": subtitle,
        "svg": svg,
    }


# --------------------------------------------------------------------------
# high level API
# --------------------------------------------------------------------------


def build_charts(payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    """Build the chart list for a report payload."""

    charts: List[Dict[str, Any]] = []
    charts.extend(_bench_charts(payload))
    charts.extend(_trace_charts(payload))
    return [chart for chart in charts if chart.get("svg")]


def _bench_charts(payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    stages = _stage_records(payload)
    if not stages:
        return []
    charts: List[Dict[str, Any]] = []
    labels = [stage["name"] for stage in stages]

    # 1. latency percentiles per stage
    latency_series = []
    latency_available = False
    for percentile in PERCENTILES:
        values: List[Optional[float]] = []
        for stage in stages:
            _key, numbers = _latency_dict(stage["metrics"])
            value = numbers.get(percentile)
            if value is None:
                value = numbers.get("avg")
            values.append(value)
            latency_available = latency_available or value is not None
        latency_series.append({"name": percentile.upper(), "values": values})
    if latency_available:
        charts.append(
            _chart(
                "latency-percentiles",
                "各阶段延迟分位对比",
                "p50 / p90 / p95 / p99（毫秒）",
                grouped_bar_chart(
                    labels,
                    latency_series,
                    unit="ms",
                    value_format="{:.0f}",
                    height=300,
                ),
            )
        )

    # 2. throughput per stage
    throughput_labels: List[str] = []
    throughput_values: List[Optional[float]] = []
    throughput_name = ""
    for stage in stages:
        name, value = _throughput(stage["metrics"])
        throughput_name = throughput_name or name
        throughput_labels.append(name or "")
        throughput_values.append(value)
    if any(value is not None for value in throughput_values):
        charts.append(
            _chart(
                "throughput",
                "各阶段吞吐量",
                throughput_name or "每秒请求数",
                grouped_bar_chart(
                    labels,
                    [
                        {
                            "name": throughput_name or "throughput",
                            "values": throughput_values,
                        }
                    ],
                    unit="",
                    value_format="{:.1f}",
                    height=280,
                ),
            )
        )

    # 3. success vs errors per stage
    success_values: List[Optional[float]] = []
    error_values: List[Optional[float]] = []
    for stage in stages:
        metrics = stage["metrics"]
        total = _first_number(metrics, ("total_requests", "sent", "sent_ok"))
        success = _first_number(
            metrics, ("success", "sent_ok", "received", "visible_pairs")
        )
        errors = _sum_numbers(metrics, ("errors", "send_errors", "ack_errors"))
        if errors is None:
            errors = _first_number(metrics, ("lost",))
        if total is None and success is not None and errors is not None:
            total = success + errors
        success_values.append(success if success is not None else total)
        error_values.append(errors)
    if any(value is not None for value in error_values + success_values):
        charts.append(
            _chart(
                "stage-success-error",
                "各阶段成功/失败分布",
                "成功数与失败数（失败为 0 时不可见）",
                grouped_bar_chart(
                    labels,
                    [
                        {"name": "成功", "values": success_values},
                        {
                            "name": "失败",
                            "values": error_values,
                            "color": "var(--fail)",
                        },
                    ],
                    unit="",
                    value_format="{:.0f}",
                    height=280,
                ),
            )
        )

    # 4. error type distribution
    error_counter: Counter = Counter()
    for stage in stages:
        for key, value in _error_types(stage["metrics"]).items():
            error_counter[key] += value
    if error_counter:
        items = sorted(error_counter.items(), key=lambda item: -item[1])
        charts.append(
            _chart(
                "error-types",
                "错误类型分布",
                "按错误类型聚合的失败次数",
                donut_chart(items, unit="次", value_format="{:.0f}"),
            )
        )

    # 5. latency histograms (bucket counters stored in stage metrics)
    for family in _histogram_families(stages):
        charts.append(
            _chart(
                f"histogram-{family['family']}",
                family["title"],
                f"{family['subtitle']}（{int(family['total'])} 个采样点）",
                horizontal_bar_chart(
                    family["items"],
                    unit="次",
                    value_format="{:.0f}",
                ),
            )
        )

    # 6. raw latency samples histogram (when the stage keeps raw samples)
    samples: List[float] = []
    for stage in stages:
        raw = stage["metrics"].get("latencies") or stage["metrics"].get(
            "latency_samples"
        )
        if isinstance(raw, list):
            for value in raw:
                if isinstance(value, (int, float)) and not isinstance(value, bool):
                    samples.append(float(value))
    if samples:
        charts.append(
            _chart(
                "latency-histogram",
                "延迟分布直方图",
                f"全部阶段共 {len(samples)} 个采样点",
                horizontal_bar_chart(
                    _histogram(samples),
                    unit="",
                    value_format="{:.0f}",
                ),
            )
        )
    return charts


def _trace_charts(payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    records = _call_records(payload)
    if not records:
        return []
    charts: List[Dict[str, Any]] = []

    durations: List[float] = []
    for record in records:
        value = record.get("duration_ms")
        if isinstance(value, (int, float)) and not isinstance(value, bool):
            durations.append(float(value))

    if durations:
        charts.append(
            _chart(
                "step-duration-histogram",
                "接口耗时分布",
                f"{len(durations)} 个调用步骤的耗时分布",
                horizontal_bar_chart(
                    _histogram(durations),
                    unit="",
                    value_format="{:.0f}",
                ),
            )
        )

    status_counter: Counter = Counter()
    for record in records:
        status = record.get("status")
        if status is not None:
            status_counter[str(status)] += 1
    if status_counter:
        charts.append(
            _chart(
                "status-distribution",
                "状态码分布",
                "各 HTTP/WS 响应状态的出现次数",
                horizontal_bar_chart(
                    sorted(status_counter.items(), key=lambda item: (-item[1], item[0])),
                    unit="次",
                    value_format="{:.0f}",
                    color="var(--accent)",
                ),
            )
        )

    grouped: Dict[str, List[float]] = defaultdict(list)
    for record in records:
        value = record.get("duration_ms")
        if isinstance(value, (int, float)) and not isinstance(value, bool):
            grouped[_endpoint_of(record)].append(float(value))
    if grouped:
        items = sorted(
            ((key, sum(values) / len(values)) for key, values in grouped.items()),
            key=lambda item: -item[1],
        )[:12]
        charts.append(
            _chart(
                "endpoint-average-duration",
                "接口平均耗时 Top",
                "按调用平均耗时排序（毫秒）",
                horizontal_bar_chart(
                    items,
                    unit="ms",
                    value_format="{:.1f}",
                ),
            )
        )

    timeline: List[Tuple[str, float]] = []
    for record in records:
        value = record.get("duration_ms")
        if isinstance(value, (int, float)) and not isinstance(value, bool):
            timeline.append(
                (f"#{record.get('seq')}", float(value))
            )
    if len(timeline) >= 2:
        charts.append(
            _chart(
                "step-timeline",
                "调用耗时时间线",
                "按调用顺序的耗时曲线（毫秒）",
                line_chart(timeline, unit="ms", value_format="{:.0f}"),
            )
        )
    return charts
