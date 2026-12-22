#!/usr/bin/env python3
"""AIM 聚合搜索（UnifiedSearch）压测工具（testsdk edition）.

通过 gateway ``GET /api/search`` 对独立搜索域做端到端压测：

1. 自动造数：注册带唯一搜索 token 的用户、建立好友关系与群聊、发送带 token 的消息；
2. 等待异步索引就绪（轮询五类 scope，避免把索引延迟算进搜索延迟）；
3. 分阶段压测聚合搜索与各 scope（users/friends/conversations/messages/
   friend_applications），支持热查询 / 混合查询 / 空结果查询、游标分页、
   RPS 限速与多 worker 并发；
4. 校验「引用-only」响应契约（不返回业务对象/正文/snippet），输出
   ``test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html}``。

用法::

  # 默认：每个 scope 一个阶段，10s / 阶段，20 个用户
  python dev-tool/bench/search_bench.py --users 20 --duration 10

  # 指定阶段与负载
  python dev-tool/bench/search_bench.py --users 50 --workers 32 \\
      --stages all,users,messages --duration 30 --rps 200 --paginate

  # 只测热查询（同一 token 反复查询），导出 JSON
  python dev-tool/bench/search_bench.py --users 20 --duration 10 \\
      --query-mode hot --output results/search_hot.json
"""

from __future__ import annotations

import argparse
import json
import os
import random
import sys
import threading
import time
import uuid
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Tuple

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from common import (  # noqa: E402
    build_friend_pairs,
    create_group_with_retry,
    make_http,
    make_ws,
    register_user,
    resolve_urls,
)

from testsdk import (  # noqa: E402
    SKIP_METRICS,
    Account,
    BenchmarkArtifacts,
    LoadGenerator,
    MetricsCollector,
    RateLimiter,
    ReportPrinter,
    SdkApiError,
    ensure_api_ok,
)

PUBLIC_SCOPES = (
    "users",
    "friends",
    "conversations",
    "messages",
    "friend_applications",
)
DEFAULT_STAGES = ("all",) + PUBLIC_SCOPES
MISS_TOKEN = "zzmissq"
FORBIDDEN_TOP_LEVEL_KEYS = ("users", "friends", "conversations", "messages", "friend_applications")
FORBIDDEN_HIT_KEYS = ("snippet", "content", "text", "title", "body")


# ===============================================================================
# Pure helpers (unit tested)
# ===============================================================================


def parse_stages(raw: str) -> List[str]:
    """Parse ``--stages`` into a deduplicated list of stage names."""

    stages: List[str] = []
    for part in str(raw or "").split(","):
        name = part.strip().lower()
        if not name:
            continue
        if name != "all" and name not in PUBLIC_SCOPES:
            raise ValueError(f"unknown search stage {name!r}")
        if name not in stages:
            stages.append(name)
    if not stages:
        raise ValueError("at least one search stage is required")
    return stages


def build_query(marker: str, query_mode: str, rng: random.Random) -> str:
    """Build a search query for the configured query mode."""

    if query_mode == "hot":
        return marker
    if query_mode == "miss":
        return f"{marker} {MISS_TOKEN}"
    # mixed: mostly broad hits, some zero-hit queries, some narrow scope token.
    roll = rng.random()
    if roll < 0.70:
        return marker
    if roll < 0.90:
        return f"{marker} {MISS_TOKEN}"
    return f"{marker} group"


def validate_search_body(body: Any) -> Tuple[int, Optional[str]]:
    """Validate the reference-only ``SearchResponse`` shape.

    Returns ``(hit_count, violation)``; ``violation`` is ``None`` on success.
    """

    if not isinstance(body, dict):
        return 0, "response body is not an object"
    for key in FORBIDDEN_TOP_LEVEL_KEYS:
        if key in body:
            return 0, f"legacy top-level key {key!r}"
    hits = body.get("hits")
    if not isinstance(hits, list):
        return 0, "missing hits list"
    for hit in hits:
        if not isinstance(hit, dict):
            return 0, "hit is not an object"
        for key in FORBIDDEN_HIT_KEYS:
            if key in hit:
                return 0, f"hit leaked field {key!r}"
        if "source_type" not in hit or "source_id" not in hit:
            return 0, "hit missing source_type/source_id"
    return len(hits), None


# ===============================================================================
# Seeding
# ===============================================================================


@dataclass
class SeedResult:
    marker: str
    accounts: List[Account] = field(default_factory=list)
    pair_count: int = 0
    conversation_id: int = 0
    messages_sent: int = 0
    ready: Dict[str, dict] = field(default_factory=dict)


def _seed_users(
    base_url: str, marker: str, users: int, quiet: bool
) -> List[Account]:
    accounts: List[Optional[Account]] = [None] * users
    failures: List[str] = []
    lock = threading.Lock()

    def one(index: int) -> None:
        email = f"srch_{marker}_{index}@aim.dev"
        username = f"Srch_{marker}_{index}"
        try:
            account = register_user(
                base_url, email=email, username=username, timeout=30.0
            )
            accounts[index] = account
        except Exception as exc:  # noqa: BLE001 - surfaced in setup error
            with lock:
                failures.append(f"{index}: {type(exc).__name__}: {exc}")

    with ThreadPoolExecutor(max_workers=max(1, min(32, users))) as pool:
        list(pool.map(one, range(users)))
    if failures and not quiet:
        print(f"    x 用户注册失败 {len(failures)}/{users}: {failures[:3]}")
    return [item for item in accounts if item is not None]


def _list_conversation_members(accounts: List[Account]) -> List[int]:
    return [account.user_id for account in accounts]


def _seed_messages(
    ws_url: str,
    owner: Account,
    conversation_id: int,
    marker: str,
    count: int,
) -> int:
    if conversation_id <= 0 or count <= 0:
        return 0
    ws = make_ws(ws_url, owner, timeout=15.0)
    sent = 0
    try:
        ws.connect()
        for index in range(count):
            ws.send_message(
                conversation_id,
                f"bench {marker} message {index}",
                "text",
            )
            sent += 1
    except Exception:
        pass
    finally:
        try:
            ws.disconnect(record=False)
        except Exception:
            pass
    return sent


def wait_search_ready(
    base_url: str,
    checks: List[dict],
    timeout: float = 20.0,
    interval: float = 1.0,
) -> Dict[str, dict]:
    """Poll ``/api/search`` until every expected scope has indexed hits.

    Each check is ``{name, account, scope, conversation_id, expected}``.
    """

    if not checks:
        return {}
    pending = {item["name"]: item for item in checks}
    result: Dict[str, dict] = {
        name: {
            "ready": False,
            "expected": int(item.get("expected", 1)),
            "hits": 0,
            "attempts": 0,
            "error": "",
        }
        for name, item in pending.items()
    }
    http = make_http(base_url, checks[0]["account"], timeout=15.0)
    deadline = time.monotonic() + max(0.0, timeout)
    try:
        while pending and time.monotonic() < deadline:
            for name in list(pending.keys()):
                item = pending[name]
                entry = result[name]
                entry["attempts"] += 1
                http.set_token(item["account"])
                params: Dict[str, Any] = {
                    "q": item.get("query") or item.get("marker", ""),
                    "limit": 100,
                }
                if item.get("scope"):
                    params["scope"] = item["scope"]
                if item.get("conversation_id"):
                    params["conversation_id"] = item["conversation_id"]
                try:
                    body = ensure_api_ok(http.get("/api/search", params=params))
                    hit_count, violation = validate_search_body(body)
                    if violation:
                        entry["error"] = violation
                        continue
                    entry["hits"] = hit_count
                    entry["error"] = ""
                    if hit_count >= entry["expected"]:
                        entry["ready"] = True
                        pending.pop(name, None)
                except SdkApiError as exc:
                    entry["error"] = f"[{exc.code}] {exc}"
            if pending:
                time.sleep(max(0.05, interval))
    finally:
        http.close()
    return result


def seed_dataset(
    args: argparse.Namespace, base_url: str, ws_url: str, writer: BenchmarkArtifacts
) -> SeedResult:
    marker = args.marker or f"s{uuid.uuid4().hex[:8]}"
    marker = marker.lower()
    seed = SeedResult(marker=marker)

    print(f"  [Setup] 注册 {args.users} 个带搜索 token 的用户（marker={marker}）...")
    t0 = time.perf_counter()
    seed.accounts = _seed_users(base_url, marker, args.users, args.quiet)
    writer.add_event(
        "seed_users",
        request_summary={"users": args.users, "prefix": "srch"},
        response_summary={"registered": len(seed.accounts)},
        ok=len(seed.accounts) >= 1,
        status=200 if seed.accounts else 500,
        duration_ms=(time.perf_counter() - t0) * 1000.0,
    )
    if not seed.accounts:
        return seed

    # Wait for the registered user profiles to be indexed by search.rpc before
    # creating friendships / conversations: group creation requires every
    # member's logic user profile to already exist.
    users_check = [
        {
            "name": "users",
            "account": seed.accounts[0],
            "scope": "users",
            "query": marker,
            "expected": min(len(seed.accounts), 100),
        }
    ]
    t0 = time.perf_counter()
    users_ready = wait_search_ready(
        base_url, users_check, timeout=args.ready_timeout, interval=1.0
    )
    writer.add_event(
        "wait_users_ready",
        request_summary={"users": len(seed.accounts)},
        response_summary=users_ready,
        ok=bool(users_ready.get("users", {}).get("ready")),
        status=200 if users_ready.get("users", {}).get("ready") else 504,
        duration_ms=(time.perf_counter() - t0) * 1000.0,
    )
    if not users_ready.get("users", {}).get("ready"):
        seed.ready = users_ready
        return seed

    pair_target = min(args.pairs, len(seed.accounts) // 2)
    if pair_target > 0:
        t0 = time.perf_counter()
        try:
            pairs = build_friend_pairs(
                seed.accounts[: pair_target * 2], base_url, timeout=30.0
            )
            seed.pair_count = len(pairs)
            error = ""
        except Exception as exc:  # noqa: BLE001
            seed.pair_count = 0
            error = f"{type(exc).__name__}: {exc}"
        writer.add_event(
            "seed_friends",
            request_summary={"pairs": pair_target},
            response_summary={"created": seed.pair_count},
            ok=seed.pair_count == pair_target,
            status=200 if seed.pair_count == pair_target else 500,
            duration_ms=(time.perf_counter() - t0) * 1000.0,
            error=error,
        )

    if len(seed.accounts) >= 2:
        t0 = time.perf_counter()
        owner = seed.accounts[0]
        member_ids = _list_conversation_members(seed.accounts[1:])
        try:
            seed.conversation_id = create_group_with_retry(
                owner,
                base_url,
                member_ids,
                f"Srch_{marker}_group",
                retries=3,
                wait=5.0,
                timeout=30.0,
            )
            error = ""
        except Exception as exc:  # noqa: BLE001
            error = f"{type(exc).__name__}: {exc}"
        writer.add_event(
            "seed_conversation",
            request_summary={"members": len(member_ids)},
            response_summary={"conversation_id": seed.conversation_id},
            ok=seed.conversation_id > 0,
            status=200 if seed.conversation_id > 0 else 500,
            duration_ms=(time.perf_counter() - t0) * 1000.0,
            error=error,
        )

    if seed.conversation_id > 0 and args.messages > 0:
        t0 = time.perf_counter()
        seed.messages_sent = _seed_messages(
            ws_url,
            seed.accounts[0],
            seed.conversation_id,
            marker,
            args.messages,
        )
        writer.add_event(
            "seed_messages",
            request_summary={
                "conversation_id": seed.conversation_id,
                "messages": args.messages,
            },
            response_summary={"sent": seed.messages_sent},
            ok=seed.messages_sent > 0,
            status=200 if seed.messages_sent > 0 else 500,
            duration_ms=(time.perf_counter() - t0) * 1000.0,
        )

    checks: List[dict] = [
        {
            "name": "all",
            "query": marker,
            "expected": 1,
        },
        {
            "name": "users",
            "scope": "users",
            "query": marker,
            "expected": min(len(seed.accounts), 100),
        },
    ]
    if seed.pair_count > 0:
        checks.extend(
            [
                {
                    "name": "friends",
                    "scope": "friends",
                    "query": marker,
                    "expected": 1,
                },
                {
                    "name": "friend_applications",
                    "scope": "friend_applications",
                    "query": marker,
                    "expected": 1,
                },
            ]
        )
    if seed.conversation_id > 0:
        checks.append(
            {
                "name": "conversations",
                "scope": "conversations",
                "query": marker,
                "expected": 1,
            }
        )
        if seed.messages_sent > 0:
            checks.append(
                {
                    "name": "messages",
                    "scope": "messages",
                    "conversation_id": seed.conversation_id,
                    "query": marker,
                    "expected": min(seed.messages_sent, 100),
                }
            )
    # Spread readiness checks across accounts so polling does not exhaust one
    # user's gateway RPS quota.
    for index, item in enumerate(checks):
        item["account"] = seed.accounts[index % len(seed.accounts)]

    print(f"  [Setup] 等待搜索索引就绪（timeout={args.ready_timeout:.0f}s）...")
    t0 = time.perf_counter()
    seed.ready = wait_search_ready(
        base_url,
        checks,
        timeout=args.ready_timeout,
        interval=1.0,
    )
    all_ready = all(item["ready"] for item in seed.ready.values())
    writer.add_event(
        "wait_search_ready",
        request_summary={"checks": [item["name"] for item in checks]},
        response_summary=seed.ready,
        ok=all_ready,
        status=200 if all_ready else 504,
        duration_ms=(time.perf_counter() - t0) * 1000.0,
        error="" if all_ready else "search index not ready before timeout",
    )
    if not args.quiet:
        summary = ", ".join(
            f"{name}={item['hits']}/{item['expected']}"
            for name, item in seed.ready.items()
        )
        print(f"    ready: {summary}")
    return seed


# ===============================================================================
# Stage runner
# ===============================================================================


class _RatePacer:
    """Smooth per-user request pacing (no blocking past a stage deadline)."""

    def __init__(self, quota_per_minute: int, window: float = 60.0):
        self._interval = window / quota_per_minute if quota_per_minute > 0 else 0.0
        self._lock = threading.Lock()
        self._next: Dict[int, float] = {}

    def wait(self, uid: int, deadline: Optional[float]) -> bool:
        if self._interval <= 0:
            return True
        now = time.monotonic()
        with self._lock:
            slot = max(now, self._next.get(uid, now))
            self._next[uid] = slot + self._interval
        while True:
            now = time.monotonic()
            if now >= slot:
                break
            if deadline is not None and now >= deadline:
                return False
            time.sleep(min(0.05, slot - now))
        if deadline is not None and time.monotonic() >= deadline:
            return False
        return True


class _WorkerContext:
    def __init__(self) -> None:
        self.http: Any = None
        self.account: Optional[Account] = None
        self.rng = random.Random(0)
        self.cursor_created_at = 0
        self.cursor_id = 0


def run_search_stage(
    *,
    base_url: str,
    accounts: List[Account],
    marker: str,
    stage: str,
    conversation_id: int,
    duration: float,
    requests: int,
    rps: float,
    ramp_up: float,
    workers: int,
    limit: int,
    query_mode: str,
    paginate: bool,
    paginate_ratio: float,
    conversation_ratio: float,
    timeout: float = 15.0,
    pacer: Optional[_RatePacer] = None,
) -> Dict[str, Any]:
    """Run one benchmark stage and return metrics plus search-specific stats."""

    metrics = MetricsCollector()
    rate_limiter = RateLimiter(rps, ramp_up)
    scope = "" if stage == "all" else stage
    stats_lock = threading.Lock()
    stats = {
        "hits_total": 0,
        "non_empty_requests": 0,
        "empty_requests": 0,
        "paginated_requests": 0,
        "has_more_responses": 0,
        "max_hits": 0,
        "contract_violations": 0,
    }
    ctx_lock = threading.Lock()
    next_worker = {"value": 0}
    local = threading.local()
    stage_seed = (hash((stage, marker)) & 0x7FFFFFFF) + int(time.time() * 1000)

    def get_ctx() -> _WorkerContext:
        ctx = getattr(local, "ctx", None)
        if ctx is not None:
            return ctx
        ctx = _WorkerContext()
        with ctx_lock:
            index = next_worker["value"]
            next_worker["value"] += 1
        ctx.account = accounts[index % len(accounts)]
        ctx.rng = random.Random(stage_seed + index)
        ctx.http = make_http(base_url, ctx.account, timeout=timeout)
        local.ctx = ctx
        return ctx

    def pre_hook() -> None:
        get_ctx()

    def post_hook() -> None:
        ctx = getattr(local, "ctx", None)
        if ctx is not None and ctx.http is not None:
            ctx.http.close()
            ctx.http = None
            local.ctx = None

    effective_duration = duration if duration > 0 else (0.0 if requests > 0 else 10.0)
    stage_deadline = (
        time.monotonic() + effective_duration
        if effective_duration > 0 and requests <= 0
        else None
    )

    def task() -> Any:
        ctx = get_ctx()
        if pacer is not None and ctx.account is not None:
            if not pacer.wait(ctx.account.user_id, stage_deadline):
                return SKIP_METRICS
        t0 = time.perf_counter()
        query = build_query(marker, query_mode, ctx.rng)
        params: Dict[str, Any] = {"q": query, "limit": limit}
        if scope:
            params["scope"] = scope
        if conversation_id > 0 and (
            stage == "messages" or stage == "all"
        ) and ctx.rng.random() < conversation_ratio:
            params["conversation_id"] = conversation_id
        use_cursor = False
        if paginate and ctx.cursor_id > 0 and ctx.rng.random() < paginate_ratio:
            params["cursor_created_at"] = ctx.cursor_created_at
            params["cursor_id"] = ctx.cursor_id
            use_cursor = True
        body = ensure_api_ok(ctx.http.get("/api/search", params=params))
        hit_count, violation = validate_search_body(body)
        elapsed = time.perf_counter() - t0
        if violation:
            with stats_lock:
                stats["contract_violations"] += 1
            metrics.record_error(elapsed, "contract_violation")
            return SKIP_METRICS
        with stats_lock:
            stats["hits_total"] += hit_count
            if hit_count > 0:
                stats["non_empty_requests"] += 1
            else:
                stats["empty_requests"] += 1
            stats["max_hits"] = max(stats["max_hits"], hit_count)
            if use_cursor:
                stats["paginated_requests"] += 1
            if body.get("has_more"):
                stats["has_more_responses"] += 1
        if body.get("has_more") and body.get("next_cursor_id"):
            ctx.cursor_created_at = int(body.get("next_cursor_created_at") or 0)
            ctx.cursor_id = int(body.get("next_cursor_id") or 0)
        else:
            ctx.cursor_created_at = 0
            ctx.cursor_id = 0
        return elapsed

    gen = LoadGenerator(
        metrics,
        rate_limiter,
        workers=max(1, workers),
        duration=effective_duration if requests <= 0 or duration > 0 else 0,
        verbose=False,
        progress=False,
    )
    snap = gen.run(task, total_target=requests, pre_hook=pre_hook, post_hook=post_hook)
    result = ReportPrinter.to_json(snap, f"search:{stage}")
    with stats_lock:
        result.update(stats)
    total = result.get("total_requests", 0) or 0
    result["hit_rate"] = (
        stats["non_empty_requests"] / total if total else 0.0
    )
    result["empty_rate"] = stats["empty_requests"] / total if total else 0.0
    result["avg_hits_per_request"] = stats["hits_total"] / total if total else 0.0
    return result


def print_stage(name: str, result: Dict[str, Any]) -> None:
    lat = result.get("latency_ms", {})
    print(
        f"    [{name}] req={result.get('total_requests', 0)} "
        f"ok={result.get('success', 0)} err={result.get('errors', 0)} "
        f"qps={result.get('avg_qps', 0):.1f} "
        f"p50={lat.get('p50', 0):.1f}ms p95={lat.get('p95', 0):.1f}ms "
        f"hit_rate={result.get('hit_rate', 0) * 100:.0f}% "
        f"avg_hits={result.get('avg_hits_per_request', 0):.1f}"
    )


# ===============================================================================
# CLI
# ===============================================================================


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="AIM 聚合搜索（UnifiedSearch）端到端压测",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument("--users", type=int, default=20, help="造数/压测用户数")
    parser.add_argument(
        "--stages",
        type=str,
        default=",".join(DEFAULT_STAGES),
        help="逗号分隔的阶段：all + users/friends/conversations/messages/friend_applications",
    )
    parser.add_argument("--workers", type=int, default=0, help="并发 worker 数（0=自动）")
    parser.add_argument("--duration", type=float, default=0, help="每阶段持续时间（秒）")
    parser.add_argument("--requests", type=int, default=0, help="每阶段总请求数（与 duration 二选一）")
    parser.add_argument("--rps", type=float, default=0, help="目标 QPS（0=不限速）")
    parser.add_argument("--ramp-up", type=float, default=0, help="限速爬坡时间（秒）")
    parser.add_argument("--limit", type=int, default=20, help="每页条数（默认 20，上限 100）")
    parser.add_argument(
        "--query-mode",
        choices=["hot", "mixed", "miss"],
        default="mixed",
        help="查询模式：hot=同一 token；mixed=热/空/窄查询混合；miss=全空结果",
    )
    parser.add_argument("--paginate", action="store_true", help="启用游标翻页压力")
    parser.add_argument(
        "--paginate-ratio",
        type=float,
        default=0.3,
        help="有游标时继续翻页的请求比例（默认 0.3）",
    )
    parser.add_argument(
        "--conversation-ratio",
        type=float,
        default=0.5,
        help="all/messages 阶段带 conversation_id 过滤的请求比例（默认 0.5）",
    )
    parser.add_argument("--pairs", type=int, default=3, help="造数好友关系对数")
    parser.add_argument("--messages", type=int, default=20, help="造数消息条数")
    parser.add_argument("--marker", type=str, default="", help="自定义搜索 token（默认随机）")
    parser.add_argument("--ready-timeout", type=float, default=60.0, help="等待索引就绪超时（秒）")
    parser.add_argument(
        "--ignore-ready",
        action="store_true",
        help="索引未就绪时仍继续压测（默认中止，避免把 0 命中当作性能结果）",
    )
    parser.add_argument(
        "--user-quota",
        type=int,
        default=90,
        help="每用户请求配额预限速（默认 90/60s，对齐 gateway 100/60s；0=不限速）",
    )
    parser.add_argument("--max-error", type=float, default=0.01, help="阶段允许的最大错误率")
    parser.add_argument("--timeout", type=float, default=15.0, help="单请求超时（秒）")
    parser.add_argument("--output", type=str, default="", help="导出 JSON 报告路径")
    parser.add_argument("--gateway", type=str, default="", help="Gateway HTTP URL")
    parser.add_argument("--artifacts-root", type=str, default="", help="Artifacts 根目录")
    parser.add_argument("--quiet", action="store_true", help="减少输出")
    return parser


def main(argv: Optional[List[str]] = None) -> None:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        stages = parse_stages(args.stages)
    except ValueError as exc:
        parser.error(str(exc))
    if args.users < 1:
        parser.error("--users must be >= 1")
    if args.duration <= 0 and args.requests <= 0:
        args.duration = 10.0
    if args.workers <= 0:
        args.workers = min(args.users, 32)

    base_url, ws_url = resolve_urls(args.gateway)
    writer = BenchmarkArtifacts(
        "benchmark:search",
        artifacts_root=args.artifacts_root or None,
        verbose=False,
    )
    print(
        f"\n  AIM 聚合搜索压测 -- users={args.users}, workers={args.workers}, "
        f"stages={','.join(stages)}, duration={args.duration}s, "
        f"requests={args.requests}, rps={args.rps or 'unlimited'}, "
        f"query_mode={args.query_mode}"
    )
    seed = seed_dataset(args, base_url, ws_url, writer)
    if not seed.accounts:
        print("  x 用户池为空，无法压测（请确认 gateway 可访问）")
        paths = writer.finalize()
        print(f"  Artifacts: {paths['dir']}")
        return
    if seed.ready and not all(item["ready"] for item in seed.ready.values()):
        failed = [name for name, item in seed.ready.items() if not item["ready"]]
        print(f"  x 搜索索引未就绪（{', '.join(failed)}），请检查 search.rpc / gateway / 消费组")
        if not args.ignore_ready:
            paths = writer.finalize()
            print(f"  Artifacts: {paths['dir']}")
            return

    pacer = _RatePacer(args.user_quota) if args.user_quota > 0 else None
    results: List[Dict[str, Any]] = []
    for index, stage in enumerate(stages, 1):
        print(f"\n  --- 阶段 {index}/{len(stages)}: {stage} ---")
        t0 = time.perf_counter()
        result = run_search_stage(
            base_url=base_url,
            accounts=seed.accounts,
            marker=seed.marker,
            stage=stage,
            conversation_id=seed.conversation_id,
            duration=args.duration,
            requests=args.requests,
            rps=args.rps,
            ramp_up=args.ramp_up,
            workers=args.workers,
            limit=args.limit,
            query_mode=args.query_mode,
            paginate=args.paginate,
            paginate_ratio=args.paginate_ratio,
            conversation_ratio=args.conversation_ratio,
            timeout=args.timeout,
            pacer=pacer,
        )
        duration_ms = (time.perf_counter() - t0) * 1000.0
        print_stage(stage, result)
        error_rate = result.get("error_rate", 0.0)
        total = int(result.get("total_requests", 0) or 0)
        checks = [
            {
                "name": "has_samples",
                "passed": total > 0,
                "message": "benchmark produced samples" if total else "no samples",
                "expected": "> 0",
                "actual": total,
            },
            {
                "name": "error_rate",
                "passed": error_rate <= args.max_error,
                "message": "错误率满足阈值"
                if error_rate <= args.max_error
                else "错误率超过阈值",
                "expected": f"<= {args.max_error}",
                "actual": error_rate,
            },
            {
                "name": "reference_only_contract",
                "passed": int(result.get("contract_violations", 0)) == 0,
                "message": "响应只返回引用，不泄露正文/snippet",
                "expected": 0,
                "actual": int(result.get("contract_violations", 0)),
            },
        ]
        writer.add_stage(
            f"stage {index}: scope={stage}",
            result,
            description=f"聚合搜索压测阶段 scope={stage}",
            checks=checks,
            metadata={
                "scope": stage,
                "users": len(seed.accounts),
                "workers": args.workers,
                "limit": args.limit,
                "duration_s": args.duration,
                "requests": args.requests,
                "rps": args.rps,
                "ramp_up_s": args.ramp_up,
                "user_quota": args.user_quota,
                "query_mode": args.query_mode,
                "paginate": args.paginate,
                "conversation_id": seed.conversation_id,
                "messages_seeded": seed.messages_sent,
                "friends_seeded": seed.pair_count,
                "gateway": base_url,
            },
            duration_ms=duration_ms,
        )
        results.append({"stage": stage, "metrics": result})

    print("\n  ===== 汇总 =====")
    for item in results:
        print_stage(item["stage"], item["metrics"])

    if args.output:
        report = {
            "config": {
                "users": args.users,
                "workers": args.workers,
                "stages": stages,
                "duration_s": args.duration,
                "requests": args.requests,
                "rps": args.rps,
                "ramp_up_s": args.ramp_up,
                "user_quota": args.user_quota,
                "limit": args.limit,
                "query_mode": args.query_mode,
                "paginate": args.paginate,
                "conversation_id": seed.conversation_id,
                "gateway": base_url,
            },
            "seed": {
                "marker": seed.marker,
                "users": len(seed.accounts),
                "pairs": seed.pair_count,
                "conversation_id": seed.conversation_id,
                "messages_sent": seed.messages_sent,
                "ready": seed.ready,
            },
            "stages": results,
        }
        os.makedirs(os.path.dirname(os.path.abspath(args.output)), exist_ok=True)
        with open(args.output, "w", encoding="utf-8") as handle:
            json.dump(report, handle, indent=2, ensure_ascii=False)
        print(f"\n  报告已保存: {args.output}")
    paths = writer.finalize()
    print(f"  Artifacts: {paths['dir']}")


if __name__ == "__main__":
    main()
