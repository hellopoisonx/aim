import unittest
import xml.etree.ElementTree as ET

from testsdk.charts import (
    build_charts,
    donut_chart,
    grouped_bar_chart,
    histogram_counts,
    horizontal_bar_chart,
    line_chart,
)
from testsdk.report import build_report_html


def _record(**kwargs):
    base = {
        "seq": 1,
        "ts": "2026-01-01T00:00:00Z",
        "case": "case",
        "kind": "http",
        "name": "step",
        "method": "GET",
        "url": "http://gateway/api/v1/me",
        "status": 200,
        "duration_ms": 12.0,
        "request_summary": None,
        "response_summary": None,
        "trace_id": "trace-1",
        "state_diff": {},
        "ok": True,
        "error": None,
    }
    base.update(kwargs)
    return base


def _bench_record(seq, name, metrics, metadata=None):
    return _record(
        seq=seq,
        case=name,
        kind="bench",
        method="BENCH",
        url=f"bench://bench/{name}",
        duration_ms=1000.0 * seq,
        request_summary=metadata or {"group_size": 50},
        response_summary=metrics,
        trace_id=None,
    )


def _bench_payload():
    metrics_a = {
        "total_requests": 1000,
        "success": 995,
        "errors": 5,
        "avg_qps": 120.5,
        "latency_ms": {"min": 1, "avg": 12, "p50": 9, "p90": 22, "p95": 30, "p99": 55},
        "latency_histogram": {"<5ms": 300, "5-10ms": 400, "10-25ms": 250},
        "error_types": {"api_429": 5},
    }
    metrics_b = {
        "total_requests": 2000,
        "success": 1990,
        "errors": 10,
        "avg_qps": 90.1,
        "latency_ms": {"min": 2, "avg": 22, "p50": 18, "p90": 44, "p95": 61, "p99": 120},
        "latency_histogram": {"<5ms": 100, "10-25ms": 900},
        "error_types": {"api_429": 8, "timeout": 2},
    }
    return {
        "run_id": "run-1",
        "name": "benchmark:demo",
        "status": "passed",
        "started_at": "2026-01-01T00:00:00Z",
        "duration_ms": 3000,
        "cases": [],
        "records": [
            _bench_record(1, "stage 1", metrics_a),
            _bench_record(2, "stage 2", metrics_b),
        ],
    }


class HistogramTests(unittest.TestCase):
    def test_histogram_counts_buckets_milliseconds(self):
        counts = histogram_counts([1, 4, 7, 30, 900, 20000])
        self.assertEqual(counts["<5ms"], 2)
        self.assertEqual(counts["5-10ms"], 1)
        self.assertEqual(counts["25-50ms"], 1)
        self.assertEqual(counts["0.5-1s"], 1)
        self.assertEqual(counts[">5s"], 1)
        self.assertEqual(sum(counts.values()), 6)


class ChartBuilderTests(unittest.TestCase):
    def test_bench_payload_yields_benchmark_charts(self):
        charts = build_charts(_bench_payload())
        ids = {chart["id"] for chart in charts}
        self.assertIn("latency-percentiles", ids)
        self.assertIn("throughput", ids)
        self.assertIn("stage-success-error", ids)
        self.assertIn("error-types", ids)
        self.assertIn("histogram-latency", ids)

    def test_empty_histogram_is_skipped(self):
        payload = _bench_payload()
        for record in payload["records"]:
            record["response_summary"]["latency_histogram"] = {
                "<5ms": 0,
                "5-10ms": 0,
            }
        ids = {chart["id"] for chart in build_charts(payload)}
        self.assertNotIn("histogram-latency", ids)

    def test_trace_payload_yields_trace_charts(self):
        payload = {
            "run_id": "run-2",
            "name": "e2e",
            "status": "passed",
            "records": [
                _record(seq=1, method="POST", url="http://g/api/v1/send", duration_ms=35.0),
                _record(seq=2, method="GET", url="http://g/api/v1/list", duration_ms=12.0),
                _record(seq=3, method="GET", url="http://g/api/v1/list", duration_ms=18.0),
            ],
        }
        ids = {chart["id"] for chart in build_charts(payload)}
        self.assertIn("step-duration-histogram", ids)
        self.assertIn("status-distribution", ids)
        self.assertIn("endpoint-average-duration", ids)
        self.assertIn("step-timeline", ids)

    def test_empty_payload_has_no_charts(self):
        self.assertEqual(build_charts({"records": []}), [])


class SvgTests(unittest.TestCase):
    def test_svg_output_is_well_formed(self):
        svgs = [
            grouped_bar_chart(
                ["stage 1", "stage 2"],
                [{"name": "p50", "values": [1.0, 2.0]}],
            ),
            horizontal_bar_chart([("<5ms", 3), ("5-10ms", 1)]),
            line_chart([("#1", 1.0), ("#2", 5.0)]),
            donut_chart([("api_429", 2), ("timeout", 1)]),
        ]
        for svg in svgs:
            self.assertTrue(svg.startswith("<svg"))
            self.assertTrue(svg.endswith("</svg>"))
            ET.fromstring(svg)

    def test_empty_inputs_render_nothing(self):
        self.assertEqual(grouped_bar_chart([], []), "")
        self.assertEqual(horizontal_bar_chart([]), "")
        self.assertEqual(line_chart([]), "")
        self.assertEqual(donut_chart([]), "")


class ReportHtmlTests(unittest.TestCase):
    def test_report_html_embeds_charts(self):
        html = build_report_html(_bench_payload())
        self.assertIn("统计图", html)
        self.assertIn("各阶段延迟分位对比", html)
        self.assertGreaterEqual(html.count("<svg"), 4)
        for svg in html.split("<svg")[1:]:
            ET.fromstring("<svg" + svg.split("</svg>")[0] + "</svg>")

    def test_report_html_without_data_has_no_chart_section(self):
        payload = {
            "run_id": "run-3",
            "name": "empty",
            "status": "passed",
            "cases": [],
            "records": [],
        }
        html = build_report_html(payload)
        self.assertNotIn("统计图", html)


if __name__ == "__main__":
    unittest.main()
