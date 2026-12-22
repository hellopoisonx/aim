#!/usr/bin/env python3
"""AIM 写扩散（write fan-out）压测工具（testsdk edition）.

用途：测量在当前“纯写扩散”推送机制下，并发量与群规模达到什么量级时
性能出现明显下降（拐点 / knee point）。

用法::

  python dev-tool/bench/fanout_bench.py --mode group \
      --group-sizes 10,50,100,200 --senders 4 --messages 20
  python dev-tool/bench/fanout_bench.py --mode concurrency \
      --group-size 100 --concurrency 1,2,4,8,16 --messages 20
  python dev-tool/bench/fanout_bench.py --mode matrix \
      --group-sizes 50,100,200 --concurrency 1,4,16 --messages 20 \
      --output fanout_report.json
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import threading
import time
import uuid
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from dataclasses import asdict, dataclass, field
from typing import Dict, List, Optional, Tuple

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from common import (  # noqa: E402
    build_user_pool,
    create_group_with_retry,
    dismiss_group,
    make_ws,
    resolve_urls,
)

from pb import ws_pb2  # noqa: E402
from testsdk import (  # noqa: E402
    Account,
    BenchmarkArtifacts,
    TokenBucket,
    UserSendPacer,
    WsConnectionError,
    histogram_counts,
    latency_stats,
    latency_stats,
)

from testsdk.recvpool import (  # noqa: E402
    EVENT_PUSH_MESSAGE,
    EVENT_SERVER_ACK,
    ReceiverPool,
)


def fmt_ms(ms: float) -> str:
    if ms < 1:
        return f"{ms * 1000:.0f}us"
    if ms < 1000:
        return f"{ms:.1f}ms"
    return f"{ms / 1000:.2f}s"


def make_content(prefix: str, seq: int, payload_bytes: int) -> str:
    base = f"{prefix}_{seq}_"
    if payload_bytes <= len(base):
        return base
    return base + "x" * (payload_bytes - len(base))


class _Msg:
    __slots__ = ("t0", "lats", "ack_error")

    def __init__(self, t0: float):
        self.t0 = t0
        self.lats: List[float] = []
        self.ack_error: str = ""


class StageTracker:
    SHARDS = 32

    def __init__(self, conversation_id: int):
        self.conversation_id = conversation_id
        self._locks = [threading.Lock() for _ in range(self.SHARDS)]
        self._msgs: List[Dict[str, _Msg]] = [dict() for _ in range(self.SHARDS)]
        self._counter_lock = threading.Lock()
        self.received = 0
        self.sent_ok = 0
        self.send_errors = 0
        self.ack_errors = 0
        self.unknown_pushes = 0
        self.first_send = 0.0
        self.last_recv = 0.0

    def _shard(self, msg_id: str) -> int:
        return hash(msg_id) % self.SHARDS

    def record_send(self, msg_id: str, t0: float) -> None:
        index = self._shard(msg_id)
        with self._locks[index]:
            self._msgs[index][msg_id] = _Msg(t0)
        with self._counter_lock:
            self.sent_ok += 1
            if self.first_send == 0.0:
                self.first_send = t0

    def mark_send_error(self, msg_id: str) -> None:
        index = self._shard(msg_id)
        removed = False
        with self._locks[index]:
            removed = self._msgs[index].pop(msg_id, None) is not None
        with self._counter_lock:
            if removed:
                self.sent_ok -= 1
            self.send_errors += 1

    def record_recv(self, msg_id: str, t: float) -> None:
        if not msg_id:
            return
        index = self._shard(msg_id)
        hit = False
        with self._locks[index]:
            msg = self._msgs[index].get(msg_id)
            if msg is not None:
                msg.lats.append(t - msg.t0)
                hit = True
        with self._counter_lock:
            if hit:
                self.received += 1
                if t > self.last_recv:
                    self.last_recv = t
            else:
                self.unknown_pushes += 1

    def record_ack(self, msg_id: str, status: int, code: int) -> None:
        if not msg_id:
            return
        if status == ws_pb2.ACK_STATUS_ACCEPTED:
            return
        index = self._shard(msg_id)
        with self._locks[index]:
            msg = self._msgs[index].get(msg_id)
            if msg is not None:
                msg.ack_error = (
                    f"server_ack_{code}" if code else f"server_ack_status_{status}"
                )
        with self._counter_lock:
            self.ack_errors += 1

    def collect(self) -> Tuple[int, int, List[float], List[float], Dict[str, int]]:
        sent_ok = 0
        received = 0
        delivery_lats: List[float] = []
        fanout_lats: List[float] = []
        ack_types: Dict[str, int] = defaultdict(int)
        for shard in self._msgs:
            for msg in shard.values():
                sent_ok += 1
                if msg.ack_error:
                    ack_types[msg.ack_error] += 1
                if msg.lats:
                    delivery_lats.extend(msg.lats)
                    fanout_lats.append(max(msg.lats))
                    received += len(msg.lats)
        return sent_ok, received, delivery_lats, fanout_lats, dict(ack_types)


@dataclass
class StageResult:
    group_size: int
    senders: int
    messages_per_sender: int
    payload_bytes: int
    connected: int = 0
    recv_workers: int = 0
    sent: int = 0
    sent_ok: int = 0
    send_errors: int = 0
    ack_errors: int = 0
    expected_deliveries: int = 0
    received: int = 0
    lost: int = 0
    delivery_ratio: float = 0.0
    latency_ms: Dict[str, float] = field(default_factory=dict)
    fanout_ms: Dict[str, float] = field(default_factory=dict)
    latency_histogram: Dict[str, int] = field(default_factory=dict)
    fanout_histogram: Dict[str, int] = field(default_factory=dict)
    send_duration_s: float = 0.0
    total_duration_s: float = 0.0
    msg_per_s: float = 0.0
    deliveries_per_s: float = 0.0
    unknown_pushes: int = 0
    quota_wait_s: float = 0.0
    ack_error_types: Dict[str, int] = field(default_factory=dict)
    degraded: bool = False
    reasons: List[str] = field(default_factory=list)
    error: str = ""




def run_stage(
    pool: List[Account],
    group_size: int,
    senders: int,
    messages: int,
    args: argparse.Namespace,
    pacer: Optional[UserSendPacer] = None,
) -> StageResult:
    res = StageResult(
        group_size=group_size,
        senders=senders,
        messages_per_sender=messages,
        payload_bytes=args.payload_bytes,
    )
    members = pool[:group_size]
    if len(members) < group_size:
        res.error = f"用户池不足: 需要 {group_size}，实际 {len(members)}"
        return res
    senders = min(senders, group_size - 1)
    if senders < 1:
        res.error = f"群规模 {group_size} 太小，没有可用于发送的成员"
        return res

    owner = members[0]
    stage_t0 = time.time()
    try:
        conv_id = create_group_with_retry(
            owner,
            args.base_url,
            [member.user_id for member in members],
            f"fanout_{group_size}_{int(time.time())}",
        )
    except Exception as exc:
        res.error = f"建群失败: {type(exc).__name__}: {exc}"
        return res

    tracker = StageTracker(conv_id)
    candidate_indices = [
        index for index, cred in enumerate(members) if cred.user_id != owner.user_id
    ]
    if pacer is not None:
        candidate_indices.sort(
            key=lambda index: pacer.remaining(members[index].user_id), reverse=True
        )
    sender_indices = candidate_indices[:senders]
    sender_set = set(sender_indices)

    def sender_on_frame(frame_type: int, payload: object, received_at: float) -> None:
        if frame_type == ws_pb2.FRAME_TYPE_PUSH_MESSAGE:
            if int(payload.conversation_id) != conv_id:
                return
            tracker.record_recv(payload.client_msg_id, received_at)
        elif frame_type == ws_pb2.FRAME_TYPE_SERVER_ACK:
            tracker.record_ack(
                payload.client_msg_id, int(payload.status), int(payload.code)
            )

    sender_conns: Dict[int, object] = {}
    conn_lock = threading.Lock()

    def connect_sender(index: int) -> None:
        ws = make_ws(args.ws_url, members[index], bench_on_frame=sender_on_frame)
        try:
            ws.connect()
        except Exception:
            return
        if ws.is_connected():
            with conn_lock:
                sender_conns[index] = ws

    receiver_items = [
        (index, members[index], False)
        for index in range(len(members))
        if index not in sender_set
    ]

    def on_pool_events(events: List[tuple]) -> None:
        for event in events:
            if event[0] == EVENT_PUSH_MESSAGE:
                tracker.record_recv(event[2], event[4])
            elif event[0] == EVENT_SERVER_ACK:
                tracker.record_ack(event[2], event[3], event[4])

    pool = ReceiverPool(
        args.ws_url,
        conv_id,
        receiver_items,
        on_events=on_pool_events,
        workers=int(getattr(args, "recv_workers", 0) or 0),
    )
    res.recv_workers = pool.workers
    pool.start()
    with ThreadPoolExecutor(
        max_workers=max(1, min(args.connect_workers, len(sender_indices) or 1))
    ) as executor:
        list(executor.map(connect_sender, sender_indices))
    receiver_ready = pool.wait_ready(timeout=60.0)
    connected_receivers = sum(1 for _, ok in receiver_ready if ok)

    res.connected = len(sender_conns) + connected_receivers
    if res.connected < 2:
        res.error = f"WS 连接不足: {res.connected}/{group_size}"
        pool.stop()
        for ws in sender_conns.values():
            ws.disconnect()
        return res

    time.sleep(args.warmup)

    active_senders = [
        (members[index], sender_conns[index])
        for index in sender_indices
        if index in sender_conns
    ]
    if not active_senders:
        res.error = "没有可用于发送的成员连接"
        pool.stop()
        for ws in sender_conns.values():
            ws.disconnect()
        return res
    res.senders = len(active_senders)
    bucket = TokenBucket(args.rps)
    send_t0 = time.time()
    seq = {"n": 0}
    seq_lock = threading.Lock()

    def sender_loop(index: int) -> None:
        cred, ws = active_senders[index]
        for _ in range(messages):
            if pacer is not None:
                pacer.acquire(cred.user_id)
            wait = bucket.acquire()
            if wait > 0:
                time.sleep(wait)
            with seq_lock:
                seq["n"] += 1
                current = seq["n"]
            msg_id = str(uuid.uuid4())
            content = make_content(f"fo{index}", current, args.payload_bytes)
            t0 = time.time()
            tracker.record_send(msg_id, t0)
            try:
                ws.send_message(conv_id, content, "text", client_msg_id=msg_id)
            except (WsConnectionError, RuntimeError):
                tracker.mark_send_error(msg_id)

    threads = [
        threading.Thread(target=sender_loop, args=(index,), daemon=True)
        for index in range(len(active_senders))
    ]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    send_t1 = time.time()

    expected_per_msg = max(0, res.connected - 1)
    deadline = time.time() + args.settle
    while time.time() < deadline:
        if tracker.sent_ok * expected_per_msg <= tracker.received:
            break
        time.sleep(0.2)

    pool.stop()
    sent_ok, received, delivery_lats, fanout_lats, ack_types = tracker.collect()
    res.sent = len(threads) * messages
    res.sent_ok = sent_ok
    res.send_errors = tracker.send_errors
    res.ack_errors = tracker.ack_errors
    res.expected_deliveries = sent_ok * expected_per_msg
    res.received = received
    res.lost = max(0, res.expected_deliveries - received)
    res.delivery_ratio = (
        received / res.expected_deliveries if res.expected_deliveries else 0.0
    )
    res.latency_ms = latency_stats(delivery_lats)
    res.fanout_ms = latency_stats(fanout_lats)
    res.latency_histogram = histogram_counts(
        [sample * 1000 for sample in delivery_lats]
    )
    res.fanout_histogram = histogram_counts(
        [sample * 1000 for sample in fanout_lats]
    )
    res.send_duration_s = send_t1 - send_t0
    res.total_duration_s = time.time() - stage_t0
    res.msg_per_s = sent_ok / res.send_duration_s if res.send_duration_s > 0 else 0.0
    span = (
        tracker.last_recv - tracker.first_send
        if tracker.last_recv > tracker.first_send
        else res.send_duration_s
    )
    res.deliveries_per_s = received / span if span > 0 else 0.0
    res.unknown_pushes = tracker.unknown_pushes
    res.ack_error_types = ack_types
    if pacer is not None:
        res.quota_wait_s = pacer.waited_s
        pacer.waited_s = 0.0

    for ws in sender_conns.values():
        try:
            ws.disconnect()
        except Exception:
            pass
    if not args.keep_groups:
        try:
            dismiss_group(owner, args.base_url, conv_id)
        except Exception as exc:
            if not args.quiet:
                print(f"    ! 解散群 {conv_id} 失败: {exc}")
    return res


def judge_stage(
    stage: StageResult,
    baseline: StageResult,
    knee_factor: float,
    min_delivery: float,
    max_error: float,
) -> List[str]:
    reasons: List[str] = []
    base_p95 = baseline.latency_ms.get("p95", 0.0)
    p95 = stage.latency_ms.get("p95", 0.0)
    if base_p95 > 0 and p95 > base_p95 * knee_factor:
        reasons.append(f"投递P95 {fmt_ms(p95)} > 基线 {fmt_ms(base_p95)} × {knee_factor}")
    if stage.expected_deliveries > 0 and stage.delivery_ratio < min_delivery:
        reasons.append(f"送达率 {stage.delivery_ratio:.2%} < {min_delivery:.2%}")
    err_rate = (
        (stage.send_errors + stage.ack_errors) / stage.sent if stage.sent else 0.0
    )
    if err_rate > max_error:
        reasons.append(f"发送错误率 {err_rate:.2%} > {max_error:.2%}")
    stage.degraded = bool(reasons)
    stage.reasons = reasons
    return reasons


def print_stage(res: StageResult) -> None:
    if res.error:
        print(f"  x 群={res.group_size} 发送者={res.senders}: {res.error}")
        return
    lat = res.latency_ms
    fan = res.fanout_ms
    flag = "  <== 明显下降" if res.degraded else ""
    print(
        f"  群={res.group_size:<5} 发送者={res.senders:<3} "
        f"在线={res.connected:<5} 送达={res.delivery_ratio:6.2%} "
        f"投递p50={fmt_ms(lat.get('p50', 0)):>8} p95={fmt_ms(lat.get('p95', 0)):>8} "
        f"p99={fmt_ms(lat.get('p99', 0)):>8} "
        f"扇出p95={fmt_ms(fan.get('p95', 0)):>8} "
        f"msg/s={res.msg_per_s:7.1f} 投递/s={res.deliveries_per_s:9.1f}{flag}"
    )
    for reason in res.reasons:
        print(f"      - {reason}")


def print_table(results: List[StageResult]) -> None:
    print()
    print("  " + "=" * 118)
    print(
        f"  {'群规模':>6} {'并发':>4} {'在线':>5} {'送达率':>8} "
        f"{'投递p50':>10} {'投递p95':>10} {'投递p99':>10} "
        f"{'扇出p95':>10} {'msg/s':>8} {'投递/s':>10} {'判定':>8}"
    )
    print("  " + "-" * 118)
    for item in results:
        if item.error:
            print(f"  {item.group_size:>6} {item.senders:>4}  失败: {item.error}")
            continue
        print(
            f"  {item.group_size:>6} {item.senders:>4} {item.connected:>5} "
            f"{item.delivery_ratio:>7.2%} "
            f"{fmt_ms(item.latency_ms.get('p50', 0)):>10} "
            f"{fmt_ms(item.latency_ms.get('p95', 0)):>10} "
            f"{fmt_ms(item.latency_ms.get('p99', 0)):>10} "
            f"{fmt_ms(item.fanout_ms.get('p95', 0)):>10} "
            f"{item.msg_per_s:>8.1f} {item.deliveries_per_s:>10.1f} "
            f"{'下降' if item.degraded else '正常':>8}"
        )
    print("  " + "=" * 118)


def parse_int_list(text: str) -> List[int]:
    return sorted({int(part.strip()) for part in text.split(",") if part.strip()})


def main() -> None:
    parser = argparse.ArgumentParser(
        description="AIM 写扩散（fan-out）压测：寻找并发量/群规模的性能拐点",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument(
        "--mode", choices=["group", "concurrency", "matrix"], default="group"
    )
    parser.add_argument("--group-sizes", type=str, default="10,50,100,200")
    parser.add_argument("--group-size", type=int, default=100)
    parser.add_argument("--concurrency", type=str, default="1,2,4,8,16")
    parser.add_argument("--senders", type=int, default=4)
    parser.add_argument("--messages", type=int, default=20)
    parser.add_argument("--rps", type=float, default=0)
    parser.add_argument("--payload-bytes", type=int, default=64)
    parser.add_argument("--warmup", type=float, default=3.0)
    parser.add_argument("--settle", type=float, default=15.0)
    parser.add_argument("--sync-wait", type=float, default=5.0)
    parser.add_argument("--connect-workers", type=int, default=32)
    parser.add_argument(
        "--recv-workers",
        type=int,
        default=0,
        help="接收端多进程 worker 数（0=按在线成员数自动选取，每进程约 40 个连接）",
    )
    parser.add_argument("--knee-factor", type=float, default=2.0)
    parser.add_argument("--min-delivery", type=float, default=0.99)
    parser.add_argument("--max-error", type=float, default=0.01)
    parser.add_argument("--output", type=str, default="")
    parser.add_argument("--gateway", type=str, default="")
    parser.add_argument("--artifacts-root", type=str, default="")
    parser.add_argument("--keep-groups", action="store_true")
    parser.add_argument("--user-quota", type=int, default=90)
    parser.add_argument("--stage-cooldown", type=float, default=0.0)
    parser.add_argument("--quiet", action="store_true")
    args = parser.parse_args()

    args.base_url, args.ws_url = resolve_urls(args.gateway)
    writer = BenchmarkArtifacts(
        "benchmark:fanout",
        artifacts_root=args.artifacts_root or None,
        verbose=False,
    )
    group_sizes = parse_int_list(args.group_sizes)
    concurrency = parse_int_list(args.concurrency)
    if args.mode == "group":
        plan = [(size, args.senders) for size in group_sizes]
        max_group = max(group_sizes) if group_sizes else args.group_size
    elif args.mode == "concurrency":
        plan = [(args.group_size, conc) for conc in concurrency]
        max_group = args.group_size
    else:
        plan = [(size, conc) for size in group_sizes for conc in concurrency]
        max_group = max(group_sizes) if group_sizes else args.group_size
    if not plan:
        print("  x 没有可执行的阶段，请检查 --group-sizes / --concurrency")
        writer.add_event(
            "invalid_plan",
            request_summary={"mode": args.mode},
            response_summary={"error": "no stages"},
            ok=False,
            status=400,
            error="no benchmark stages",
        )
        writer.finalize()
        return

    print(
        f"\n  AIM 写扩散压测 -- mode={args.mode}, 阶段数={len(plan)}, "
        f"每发送者消息数={args.messages}, payload={args.payload_bytes}B"
        + (f", RPS={args.rps}" if args.rps > 0 else "")
    )
    print(
        "  注：投递延迟/吞吐为端到端口径（含客户端接收解帧尾部）；接收端使用多进程 worker"
        f"（--recv-workers={args.recv_workers or 'auto'}），服务端推送上限见 Tempo"
        " gateway.rocketmq.push.consume span"
    )
    pool_t0 = time.perf_counter()
    print(f"  [1/2] 注册用户池（{max_group} 个）...")
    pool = build_user_pool(
        max_group,
        args.base_url,
        prefix="fanout",
        quiet=args.quiet,
        timeout=30.0,
    )
    writer.add_event(
        "register_user_pool",
        request_summary={"users": max_group, "gateway": args.base_url},
        response_summary={"ready": len(pool), "requested": max_group},
        ok=len(pool) >= 2,
        status=200 if len(pool) >= 2 else 500,
        duration_ms=(time.perf_counter() - pool_t0) * 1000.0,
    )
    if len(pool) < 2:
        print("  x 用户池不足，无法继续（请确认 gateway 可访问）")
        writer.finalize()
        return
    if args.sync_wait > 0:
        print(f"  ... 等待用户事件同步到 logic 库（{args.sync_wait:.0f}s）...")
        time.sleep(args.sync_wait)

    print("  [2/2] 逐阶段压测...")
    results: List[StageResult] = []
    baselines: Dict[int, StageResult] = {}
    knees: List[Dict] = []
    pacer = UserSendPacer(args.user_quota) if args.user_quota > 0 else None
    for index, (group_size, senders) in enumerate(plan, 1):
        print(
            f"\n  --- 阶段 {index}/{len(plan)}: 群规模={group_size}, 并发发送者={senders} ---"
        )
        res = run_stage(pool, group_size, senders, args.messages, args, pacer=pacer)
        results.append(res)
        if not res.error:
            series_key = group_size if args.mode == "matrix" else 0
            baseline = baselines.get(series_key)
            if baseline is None:
                baselines[series_key] = res
            else:
                judge_stage(
                    res,
                    baseline,
                    args.knee_factor,
                    args.min_delivery,
                    args.max_error,
                )
                if res.degraded and not any(k["series"] == series_key for k in knees):
                    knees.append(
                        {
                            "series": series_key,
                            "group_size": res.group_size,
                            "senders": res.senders,
                            "reasons": res.reasons,
                        }
                    )
        error_rate = (
            (res.send_errors + res.ack_errors) / res.sent if res.sent else 0.0
        )
        writer.add_stage(
            f"stage {index}: group={group_size} senders={senders}",
            asdict(res),
            description=f"写扩散压测阶段 group={group_size} senders={senders}",
            checks=[
                {
                    "name": "stage_completed",
                    "passed": not bool(res.error),
                    "message": res.error or "stage completed",
                    "expected": "no error",
                    "actual": res.error or "ok",
                },
                {
                    "name": "delivery_ratio",
                    "passed": (not res.error)
                    and res.delivery_ratio >= args.min_delivery,
                    "message": "送达率满足阈值",
                    "expected": f">= {args.min_delivery}",
                    "actual": res.delivery_ratio,
                },
                {
                    "name": "error_rate",
                    "passed": (not res.error) and error_rate <= args.max_error,
                    "message": "错误率满足阈值",
                    "expected": f"<= {args.max_error}",
                    "actual": error_rate,
                },
            ],
            metadata={
                "mode": args.mode,
                "group_size": group_size,
                "senders": senders,
                "messages_per_sender": args.messages,
                "payload_bytes": args.payload_bytes,
                "rps": args.rps,
                "gateway": args.base_url,
            },
            duration_ms=res.total_duration_s * 1000.0,
            error=res.error,
        )
        print_stage(res)
        if args.stage_cooldown > 0 and index < len(plan):
            time.sleep(args.stage_cooldown)
    print_table(results)
    print("\n  结论:")
    if knees:
        for knee in knees:
            print(
                f"    - 群规模 {knee['group_size']} / 并发 {knee['senders']} 时出现明显下降："
                + "；".join(knee["reasons"])
            )
    else:
        print(
            "    - 在本次扫描范围内未出现明显下降（可继续放大 --group-sizes / --concurrency）"
        )
    if args.output:
        report = {
            "mode": args.mode,
            "config": {
                "messages_per_sender": args.messages,
                "rps": args.rps,
                "payload_bytes": args.payload_bytes,
                "warmup_s": args.warmup,
                "settle_s": args.settle,
                "knee_factor": args.knee_factor,
                "min_delivery": args.min_delivery,
                "max_error": args.max_error,
                "gateway": args.base_url,
                "recv_workers": args.recv_workers,
                "measurement_note": "端到端投递延迟/吞吐含客户端接收解帧尾部；服务端推送上限见 Tempo gateway.rocketmq.push.consume span",
            },
            "stages": [asdict(item) for item in results],
            "knees": knees,
        }
        with open(args.output, "w", encoding="utf-8") as handle:
            json.dump(report, handle, indent=2, ensure_ascii=False)
        print(f"\n  报告已保存: {args.output}")
    paths = writer.finalize()
    print(f"  Artifacts: {paths['dir']}")


if __name__ == "__main__":
    main()
