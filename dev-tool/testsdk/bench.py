from __future__ import annotations

import concurrent.futures
import json
import os
import sys
import threading
import time
from collections import defaultdict, deque
from dataclasses import dataclass, field
from typing import Any, Callable, Dict, List, Optional

# Sentinel returned by a task to signal it recorded its own metrics.
SKIP_METRICS = object()


def percentile(sorted_values: list[float], p: float) -> float:
    if not sorted_values:
        return 0.0
    index = int(len(sorted_values) * p)
    return sorted_values[min(index, len(sorted_values) - 1)]


def latency_stats(samples_s: list[float]) -> dict[str, float]:
    """Return latency statistics in milliseconds (min/avg/p50/p90/p95/p99/max)."""

    if not samples_s:
        return {
            "min": 0.0,
            "avg": 0.0,
            "p50": 0.0,
            "p90": 0.0,
            "p95": 0.0,
            "p99": 0.0,
            "max": 0.0,
        }
    values = sorted(samples_s)
    size = len(values)
    return {
        "min": values[0] * 1000,
        "avg": (sum(values) / size) * 1000,
        "p50": percentile(values, 0.50) * 1000,
        "p90": percentile(values, 0.90) * 1000,
        "p95": percentile(values, 0.95) * 1000,
        "p99": percentile(values, 0.99) * 1000,
        "max": values[-1] * 1000,
    }


@dataclass
class MetricsSnapshot:
    total: int = 0
    success: int = 0
    errors: int = 0
    latencies: List[float] = field(default_factory=list)
    error_types: Dict[str, int] = field(default_factory=dict)
    start_time: float = 0.0

    @property
    def error_rate(self) -> float:
        return self.errors / self.total if self.total else 0.0

    @property
    def elapsed(self) -> float:
        return max(0.0, time.time() - self.start_time) if self.start_time else 0.0

    @property
    def qps(self) -> float:
        return self.total / self.elapsed if self.elapsed > 0 else 0.0

    def latency_stats(self) -> Dict[str, float]:
        return latency_stats(self.latencies)


class MetricsCollector:
    """Thread-safe benchmark metrics collector."""

    def __init__(self):
        self._lock = threading.Lock()
        self._total = 0
        self._success = 0
        self._errors = 0
        self._latencies: List[float] = []
        self._error_types: Dict[str, int] = defaultdict(int)
        self._start_time = time.time()

    def record_success(self, latency_s: float) -> None:
        with self._lock:
            self._total += 1
            self._success += 1
            self._latencies.append(latency_s)

    def record_error(self, latency_s: float, error_type: str = "unknown") -> None:
        with self._lock:
            self._total += 1
            self._errors += 1
            self._latencies.append(latency_s)
            self._error_types[error_type] += 1

    def snapshot(self) -> MetricsSnapshot:
        with self._lock:
            return MetricsSnapshot(
                total=self._total,
                success=self._success,
                errors=self._errors,
                latencies=list(self._latencies),
                error_types=dict(self._error_types),
                start_time=self._start_time,
            )

    def reset(self) -> None:
        with self._lock:
            self._total = 0
            self._success = 0
            self._errors = 0
            self._latencies.clear()
            self._error_types.clear()
            self._start_time = time.time()

    def merge(self, other: MetricsSnapshot) -> None:
        with self._lock:
            self._total += other.total
            self._success += other.success
            self._errors += other.errors
            self._latencies.extend(other.latencies)
            for key, value in other.error_types.items():
                self._error_types[key] += value


class RateLimiter:
    """Token bucket rate limiter with optional linear ramp-up."""

    def __init__(self, target_rps: float = 0, ramp_up_seconds: float = 0):
        self._target_rps = float(target_rps)
        self._ramp_up = float(ramp_up_seconds)
        self._rate = 0.0 if ramp_up_seconds > 0 else self._target_rps
        self._tokens = 1.0 if self._ramp_up <= 0 and self._target_rps > 0 else 0.0
        self._capacity = max(1.0, self._target_rps * 0.5) if self._target_rps > 0 else 1.0
        self._last_refill = time.monotonic()
        self._start_time = time.monotonic()
        self._lock = threading.Lock()

    @property
    def unlimited(self) -> bool:
        return self._target_rps <= 0

    def _update_rate(self) -> None:
        if self._ramp_up <= 0 or self._target_rps <= 0:
            return
        elapsed = time.monotonic() - self._start_time
        if elapsed >= self._ramp_up:
            self._rate = self._target_rps
        else:
            self._rate = self._target_rps * (elapsed / self._ramp_up)

    def acquire(self) -> float:
        """Acquire one token. Returns wait time in seconds (0 = immediate)."""

        if self.unlimited:
            return 0.0
        with self._lock:
            self._update_rate()
            if self._rate <= 0:
                return 0.01
            now = time.monotonic()
            elapsed = now - self._last_refill
            self._tokens = min(self._capacity, self._tokens + elapsed * self._rate)
            self._last_refill = now
            if self._tokens >= 1.0:
                self._tokens -= 1.0
                return 0.0
            wait = (1.0 - self._tokens) / self._rate
            self._tokens = 0.0
            return wait


class TokenBucket(RateLimiter):
    """Simple global token bucket (rps <= 0 means unlimited)."""

    def __init__(self, rps: float = 0):
        super().__init__(target_rps=rps, ramp_up_seconds=0)


class UserSendPacer:
    """Per-user sliding-window quota shared by benchmark stages.

    Gateway counts WS SEND_MESSAGE and REST requests in the same
    ``(device_id, user_id)`` window (default 100 requests / 60s).
    """

    def __init__(self, quota: int, window: float = 60.0):
        self._quota = int(quota)
        self._window = float(window)
        self._lock = threading.Lock()
        self._hist: Dict[int, deque] = defaultdict(deque)
        self.waited_s = 0.0

    def _evict(self, uid: int, now: float) -> None:
        history = self._hist[uid]
        while history and now - history[0] >= self._window:
            history.popleft()

    def remaining(self, uid: int) -> int:
        if self._quota <= 0:
            return 1 << 30
        with self._lock:
            self._evict(uid, time.monotonic())
            return max(0, self._quota - len(self._hist[uid]))

    def acquire(self, uid: int) -> None:
        if self._quota <= 0:
            return
        while True:
            with self._lock:
                now = time.monotonic()
                self._evict(uid, now)
                history = self._hist[uid]
                if len(history) < self._quota:
                    history.append(now)
                    return
                wait = self._window - (now - history[0]) + 0.05
            time.sleep(min(wait, 5.0))
            with self._lock:
                self.waited_s += min(wait, 5.0)


class ReportPrinter:
    """Console progress/summary rendering for benchmark runs."""

    @staticmethod
    def format_duration(seconds: float) -> str:
        if seconds < 60:
            return f"{seconds:.1f}s"
        minutes, rest = divmod(seconds, 60)
        return f"{int(minutes)}m{rest:.0f}s"

    @staticmethod
    def format_latency(ms: float) -> str:
        if ms < 1:
            return f"{ms * 1000:.0f}us"
        if ms < 1000:
            return f"{ms:.1f}ms"
        return f"{ms / 1000:.2f}s"

    @staticmethod
    def _bar(current: int, total: int, width: int = 30) -> str:
        if total == 0:
            return "[" + " " * width + "]"
        filled = int(width * current / total)
        return "[" + "=" * filled + " " * (width - filled) + "]"

    @classmethod
    def progress_line(
        cls, snap: MetricsSnapshot, total_target: int = 0, label: str = ""
    ) -> str:
        lat = snap.latency_stats()
        parts: list[str] = []
        if label:
            parts.append(f"[{label}]")
        if total_target > 0:
            parts.append(cls._bar(snap.total, total_target))
            parts.append(f"{snap.total / total_target * 100:.0f}%")
        parts.append(f"req={snap.total}")
        if snap.errors > 0:
            parts.append(f"err={snap.errors}")
        parts.append(f"qps={snap.qps:.1f}")
        parts.append(f"p50={cls.format_latency(lat['p50'])}")
        parts.append(f"p95={cls.format_latency(lat['p95'])}")
        parts.append(f"p99={cls.format_latency(lat['p99'])}")
        return "  ".join(parts)

    @classmethod
    def summary(cls, snap: MetricsSnapshot, title: str = "Benchmark Results") -> str:
        lat = snap.latency_stats()
        upper = title.upper()
        sep = "-" * 60
        lines = [
            sep,
            f"  {upper}",
            sep,
            f"  Duration:        {cls.format_duration(snap.elapsed)}",
            f"  Total Requests:  {snap.total}",
            f"  Success:         {snap.success}",
            f"  Errors:          {snap.errors} ({snap.error_rate * 100:.1f}%)",
            f"  Avg QPS:         {snap.qps:.1f}",
            "  -- Latency (ms) --",
            f"  Min: {cls.format_latency(lat['min']):>8}   "
            f"Avg: {cls.format_latency(lat['avg']):>8}   "
            f"Max: {cls.format_latency(lat['max']):>8}",
            f"  P50: {cls.format_latency(lat['p50']):>8}   "
            f"P90: {cls.format_latency(lat['p90']):>8}   "
            f"P95: {cls.format_latency(lat['p95']):>8}   "
            f"P99: {cls.format_latency(lat['p99']):>8}",
        ]
        if snap.error_types:
            lines.append("  -- Error Types --")
            for error_type, count in sorted(
                snap.error_types.items(), key=lambda item: -item[1]
            ):
                lines.append(f"  {error_type}: {count}")
        lines.append("  -- Latency Histogram --")
        for label, count, bar in cls.build_histogram(snap.latencies):
            lines.append(f"  {label:>8}  {bar}  ({count})")
        lines.append(sep)
        return "\n".join(lines)

    @classmethod
    def build_histogram(cls, latencies_s: List[float]) -> List[tuple]:
        if not latencies_s:
            return []
        buckets = [
            (0, 0.001, "< 1ms"),
            (0.001, 0.005, "1-5ms"),
            (0.005, 0.010, "5-10ms"),
            (0.010, 0.025, "10-25ms"),
            (0.025, 0.050, "25-50ms"),
            (0.050, 0.100, "50-100ms"),
            (0.100, 0.250, "100-250ms"),
            (0.250, 0.500, "250-500ms"),
            (0.500, 1.000, "0.5-1s"),
            (1.000, 5.000, "1-5s"),
            (5.000, 30.000, "5-30s"),
            (30.000, float("inf"), "> 30s"),
        ]
        counts = [0] * len(buckets)
        for lat in latencies_s:
            for index, (low, high, _) in enumerate(buckets):
                if low <= lat < high:
                    counts[index] += 1
                    break
        max_count = max(counts) if counts else 1
        bar_width = 20
        result = []
        for (_, _, label), count in zip(buckets, counts):
            filled = int(bar_width * count / max_count) if count else 0
            bar = "#" * filled + "." * (bar_width - filled)
            if count:
                result.append((label, count, bar))
        return result

    @classmethod
    def to_json(cls, snap: MetricsSnapshot, title: str = "benchmark") -> dict:
        return {
            "title": title,
            "duration_s": snap.elapsed,
            "total_requests": snap.total,
            "success": snap.success,
            "errors": snap.errors,
            "error_rate": snap.error_rate,
            "avg_qps": snap.qps,
            "latency_ms": snap.latency_stats(),
            "error_types": snap.error_types,
        }


class LoadGenerator:
    """Concurrent load generator with rate limiting and metrics collection."""

    def __init__(
        self,
        metrics: MetricsCollector,
        rate_limiter: RateLimiter,
        workers: int = 10,
        duration: float = 0,
        verbose: bool = True,
        progress: bool = True,
    ):
        self.metrics = metrics
        self.rate_limiter = rate_limiter
        self.workers = max(1, int(workers))
        self.duration = float(duration)
        self.verbose = verbose
        self.progress = progress
        self._stop = threading.Event()
        self._total_target = 0
        self._dispatch_lock = threading.Lock()
        self._dispatched = 0
        self._started_at = time.time()

    def run(
        self,
        task_fn: Callable[[], Optional[float]],
        total_target: int = 0,
        pre_hook: Optional[Callable[[], None]] = None,
        post_hook: Optional[Callable[[], None]] = None,
    ) -> MetricsSnapshot:
        self._total_target = int(total_target)
        self._stop.clear()
        self._dispatched = 0
        self.metrics.reset()
        self._started_at = self.metrics.snapshot().start_time
        progress_thread: threading.Thread | None = None
        if self.verbose and self.progress:
            progress_thread = threading.Thread(
                target=self._progress_reporter, daemon=True
            )
            progress_thread.start()
        try:
            with concurrent.futures.ThreadPoolExecutor(
                max_workers=self.workers
            ) as pool:
                futures = [
                    pool.submit(
                        self._worker_loop,
                        task_fn,
                        total_target,
                        pre_hook,
                        post_hook,
                    )
                    for _ in range(self.workers)
                ]
                timeout = self.duration if self.duration > 0 else None
                done, pending = concurrent.futures.wait(
                    futures, timeout=timeout
                )
                if pending:
                    self._stop.set()
                    for future in pending:
                        future.cancel()
                    concurrent.futures.wait(pending, timeout=2.0)
                for future in done:
                    try:
                        future.result()
                    except Exception:
                        pass
                for future in pending:
                    if future.done() and not future.cancelled():
                        try:
                            future.result()
                        except Exception:
                            pass
        except KeyboardInterrupt:
            if self.verbose:
                print("\n  [!] Interrupted -- collecting intermediate results...")
            self._stop.set()
        finally:
            self._stop.set()
            if progress_thread is not None:
                progress_thread.join(timeout=1.5)
        snapshot = self.metrics.snapshot()
        if self.verbose:
            print()
            print(ReportPrinter.summary(snapshot))
        return snapshot

    def _worker_loop(
        self,
        task_fn: Callable[[], Optional[float]],
        total_target: int,
        pre_hook: Optional[Callable[[], None]],
        post_hook: Optional[Callable[[], None]],
    ) -> None:
        if pre_hook:
            pre_hook()
        try:
            while not self._stop.is_set():
                if total_target > 0:
                    with self._dispatch_lock:
                        if self._dispatched >= total_target:
                            break
                        self._dispatched += 1
                wait = self.rate_limiter.acquire()
                if wait > 0:
                    time.sleep(wait)
                    if self._stop.is_set():
                        break
                if (
                    self.duration > 0
                    and time.time() - self._started_at > self.duration
                ):
                    self._stop.set()
                    break
                started = time.time()
                try:
                    result = task_fn()
                    if result is not SKIP_METRICS:
                        self.metrics.record_success(result if isinstance(result, (int, float)) else time.time() - started)
                except Exception as exc:
                    latency = time.time() - started
                    code = getattr(exc, "code", None)
                    if isinstance(code, int):
                        error_type = f"api_{code}"
                    else:
                        error_type = type(exc).__name__
                    self.metrics.record_error(latency, error_type)
        finally:
            if post_hook:
                post_hook()

    def _progress_reporter(self) -> None:
        while not self._stop.is_set():
            time.sleep(1.0)
            if self._stop.is_set():
                break
            snap = self.metrics.snapshot()
            line = ReportPrinter.progress_line(snap, self._total_target)
            sys.stderr.write(f"\r{line}\033[K")
            sys.stderr.flush()


def save_report(snapshot: MetricsSnapshot, path: str, title: str = "benchmark") -> None:
    data = ReportPrinter.to_json(snapshot, title)
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(data, handle, indent=2, ensure_ascii=False)
    print(f"  Report saved to {path}")


class MuteContext:
    """Suppress stdout (and optionally stderr) during a benchmark phase."""

    def __init__(self, mute: bool = True, mute_stderr: bool = False):
        self._mute = mute
        self._mute_stderr = mute_stderr
        self._saved_stdout: Any = None
        self._saved_stderr: Any = None
        self._devnull: Any = None

    def __enter__(self) -> "MuteContext":
        if self._mute:
            self._devnull = open(os.devnull, "w")
            self._saved_stdout = sys.stdout
            sys.stdout = self._devnull
            if self._mute_stderr:
                self._saved_stderr = sys.stderr
                sys.stderr = self._devnull
        return self

    def __exit__(self, *args: Any) -> bool:
        if self._mute:
            if self._saved_stdout is not None:
                sys.stdout = self._saved_stdout
            if self._saved_stderr is not None:
                sys.stderr = self._saved_stderr
            if self._devnull is not None:
                try:
                    self._devnull.close()
                except Exception:
                    pass
        return False


_ = os  # os is used by MuteContext
