#!/usr/bin/env python3
"""AIM 读写混合（游标推送 + 时间线拉取）压测工具（testsdk edition）.

core 按会话活跃关注设备数（客户端上报 FRAME_TYPE_FOCUS_CONVERSATION，默认阈值
50）决定投递模式：达到阈值只推时间线游标，客户端按游标拉时间线取正文；低于阈值
仍走写扩散正文。脚本为每个成员上报关注并模拟真实客户端（收到游标 → 按本地游标
拉时间线），用「消息可见」作为统一口径的端到端指标。
"""

from __future__ import annotations

import argparse
import json
import os
import queue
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
    make_http,
    make_ws,
    resolve_urls,
)

from pb import ws_pb2  # noqa: E402
from testsdk import (  # noqa: E402
    Account,
    BenchmarkArtifacts,
    SdkApiError,
    TokenBucket,
    UserSendPacer,
    ensure_api_ok,
    histogram_counts,
    latency_stats,
)

from testsdk.recvpool import (  # noqa: E402
    EVENT_PUSH_MESSAGE,
    EVENT_SERVER_ACK,
    EVENT_TIMELINE_CURSOR,
    ReceiverPool,
)

PASSWORD = "bench123456"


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


class MixedTracker:
    """Track send → visible timing for write-fanout and cursor-pull modes."""

    def __init__(self, conversation_id: int):
        self.conversation_id = conversation_id
        self._lock = threading.Lock()
        self._sent: Dict[str, float] = {}
        self._visible: set = set()
        self._visible_lats: List[float] = []
        self._visible_per_msg: Dict[str, int] = defaultdict(int)
        self._push_lats: List[float] = []
        self._cursor_events: Dict[int, List[Tuple[int, float]]] = defaultdict(list)
        self._msg_to_client: Dict[int, str] = {}
        self._pull_lats: List[float] = []
        self._pull_count = 0
        self._pull_msgs = 0
        self._pull_bytes = 0
        self._pull_errors: Dict[str, int] = defaultdict(int)
        self._push_frames = 0
        self._cursor_frames = 0
        self._push_bytes = 0
        self._ack_errors = 0
        self._send_errors = 0
        self._sent_ok = 0
        self._first_send = 0.0
        self._last_push = 0.0
        self._self_uids: set = set()

    def record_send(self, client_msg_id: str, t0: float) -> None:
        with self._lock:
            self._sent[client_msg_id] = t0
            self._sent_ok += 1
            if self._first_send == 0.0:
                self._first_send = t0

    def mark_send_error(self, client_msg_id: str) -> None:
        with self._lock:
            self._sent.pop(client_msg_id, None)
            self._sent_ok -= 1
            self._send_errors += 1

    def set_self_uids(self, uids) -> None:
        with self._lock:
            self._self_uids = set(uids)

    def record_ack_error(self) -> None:
        with self._lock:
            self._ack_errors += 1

    def sent_times(self) -> Dict[str, float]:
        with self._lock:
            return dict(self._sent)

    def record_push(
        self, uid: int, client_msg_id: str, t: float, payload_bytes: int = 0
    ) -> None:
        with self._lock:
            self._push_frames += 1
            self._push_bytes += payload_bytes
            if t > self._last_push:
                self._last_push = t
            t0 = self._sent.get(client_msg_id)
            if t0 is not None:
                self._push_lats.append(t - t0)
                self._mark_visible_locked(client_msg_id, t, uid)

    def record_cursor(self, uid: int, message_id: int, t: float) -> None:
        with self._lock:
            self._cursor_frames += 1
            self._cursor_events[message_id].append((uid, t))
            if t > self._last_push:
                self._last_push = t

    def record_pull(self, latency: float, messages: List[dict], uid: int, t: float) -> None:
        with self._lock:
            self._pull_count += 1
            self._pull_lats.append(latency)
            self._pull_msgs += len(messages)
            for message in messages:
                self._pull_bytes += len(message.get("content") or "")
                client_msg_id = message.get("client_msg_id") or ""
                mid = message.get("id") or 0
                if mid and client_msg_id:
                    self._msg_to_client[int(mid)] = client_msg_id
                if client_msg_id:
                    self._mark_visible_locked(client_msg_id, t, uid)

    def _mark_visible_locked(self, client_msg_id: str, t: float, uid: int = -1) -> None:
        t0 = self._sent.get(client_msg_id)
        if t0 is None:
            return
        if uid in self._self_uids:
            return
        key = (uid, client_msg_id)
        if key in self._visible:
            return
        self._visible.add(key)
        self._visible_lats.append(t - t0)
        self._visible_per_msg[client_msg_id] += 1

    def record_pull_error(self, kind: str) -> None:
        with self._lock:
            self._pull_errors[kind] += 1

    def collect(self) -> Dict:
        with self._lock:
            cursor_lats: List[float] = []
            sent = dict(self._sent)
            for mid, events in self._cursor_events.items():
                client_msg_id = self._msg_to_client.get(mid)
                if not client_msg_id:
                    continue
                t0 = sent.get(client_msg_id)
                if t0 is None:
                    continue
                for _, event_time in events:
                    cursor_lats.append(event_time - t0)
            return {
                "sent_ok": self._sent_ok,
                "send_errors": self._send_errors,
                "ack_errors": self._ack_errors,
                "visible_pairs": len(self._visible),
                "visible_lats": list(self._visible_lats),
                "visible_per_msg": dict(self._visible_per_msg),
                "push_lats": list(self._push_lats),
                "cursor_lats": cursor_lats,
                "pull_lats": list(self._pull_lats),
                "pull_count": self._pull_count,
                "pull_msgs": self._pull_msgs,
                "pull_bytes": self._pull_bytes,
                "pull_errors": dict(self._pull_errors),
                "push_frames": self._push_frames,
                "cursor_frames": self._cursor_frames,
                "push_bytes": self._push_bytes,
                "first_send": self._first_send,
                "last_push": self._last_push,
            }


class Member:
    __slots__ = ("cred", "rest", "ws", "cursor", "dirty", "queued", "lock", "focused")

    def __init__(self, cred: Account, base_url: str):
        self.cred = cred
        self.rest = make_http(base_url, cred)
        self.ws = None
        self.cursor = 0
        self.dirty = False
        self.queued = False
        self.lock = threading.Lock()
        # focused marks members that report FOCUS_CONVERSATION for the group.
        self.focused = False


def _enqueue(member: Member, pull_q: "queue.Queue") -> None:
    with member.lock:
        member.dirty = True
        if member.queued:
            return
        member.queued = True
    pull_q.put(member)


def _pull_worker(
    tracker: MixedTracker,
    conv_id: int,
    args: argparse.Namespace,
    pull_q: "queue.Queue",
    stop: threading.Event,
) -> None:
    while not stop.is_set():
        try:
            member = pull_q.get(timeout=0.2)
        except queue.Empty:
            continue
        if args.pull_debounce > 0:
            time.sleep(args.pull_debounce)
        while not stop.is_set():
            with member.lock:
                member.queued = False
                member.dirty = False
                cursor = member.cursor
            t0 = time.time()
            try:
                response = member.rest.get(
                    f"/api/conversations/timeline/{conv_id}",
                    params={"after_cursor": cursor, "limit": args.pull_limit},
                )
                body = ensure_api_ok(response)
            except SdkApiError as exc:
                tracker.record_pull_error(f"api_{exc.code}")
                if exc.code == 42900:
                    time.sleep(args.rate_limit_backoff)
                    _enqueue(member, pull_q)
                break
            except Exception as exc:
                tracker.record_pull_error(type(exc).__name__)
                break
            t1 = time.time()
            messages = body.get("messages") or []
            tracker.record_pull(t1 - t0, messages, member.cred.user_id, t1)
            next_cursor = int(body.get("next_cursor") or cursor)
            with member.lock:
                member.cursor = next_cursor
                need_more = member.dirty
            if body.get("has_more") or need_more:
                continue
            break


@dataclass
class StageResult:
    group_size: int
    senders: int
    messages_per_sender: int
    payload_bytes: int
    mode: str = ""
    threshold: int = 0
    connected: int = 0
    focused: int = 0
    recv_workers: int = 0
    conv_id: int = 0
    no_pull: bool = False
    sent: int = 0
    sent_ok: int = 0
    send_errors: int = 0
    ack_errors: int = 0
    expected_visible: int = 0
    visible_pairs: int = 0
    visible_ratio: float = 0.0
    push_frames: int = 0
    cursor_frames: int = 0
    push_delivery_ratio: float = 0.0
    visible_ms: Dict[str, float] = field(default_factory=dict)
    push_ms: Dict[str, float] = field(default_factory=dict)
    pull_ms: Dict[str, float] = field(default_factory=dict)
    visible_histogram: Dict[str, int] = field(default_factory=dict)
    push_histogram: Dict[str, int] = field(default_factory=dict)
    pull_histogram: Dict[str, int] = field(default_factory=dict)
    pull_count: int = 0
    pull_msgs: int = 0
    pull_per_msg: float = 0.0
    pull_per_member_msg: float = 0.0
    pull_errors: Dict[str, int] = field(default_factory=dict)
    visible_per_msg: Dict[str, int] = field(default_factory=dict)
    payload_bytes_total: int = 0
    bytes_per_member_msg: float = 0.0
    send_duration_s: float = 0.0
    total_duration_s: float = 0.0
    msg_per_s: float = 0.0
    visible_per_s: float = 0.0
    push_per_s: float = 0.0
    visible_per_send_s: float = 0.0
    quota_wait_s: float = 0.0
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
        threshold=args.threshold,
    )
    members_creds = pool[:group_size]
    if len(members_creds) < group_size:
        res.error = f"用户池不足: 需要 {group_size}，实际 {len(members_creds)}"
        return res
    senders = min(senders, group_size - 1)
    if senders < 1:
        res.error = f"群规模 {group_size} 太小，没有可用于发送的成员"
        return res
    owner = members_creds[0]
    stage_t0 = time.time()
    try:
        conv_id = create_group_with_retry(
            owner,
            args.base_url,
            [member.user_id for member in members_creds],
            f"mixed_{group_size}_{int(time.time())}",
        )
    except Exception as exc:
        res.error = f"建群失败: {type(exc).__name__}: {exc}"
        return res

    tracker = MixedTracker(conv_id)
    pull_q: "queue.Queue" = queue.Queue()
    stop = threading.Event()

    members: List[Member] = [Member(cred, args.base_url) for cred in members_creds]
    # 只有前 focus_n 个成员上报 FOCUS_CONVERSATION（--focus-ratio），其余成员不关注，
    # 用于验证 core 按「活跃关注设备数」而不是群成员数选择投递模式。
    focus_n = max(0, min(len(members), int(round(group_size * args.focus_ratio))))
    for index, member in enumerate(members):
        member.focused = index < focus_n

    candidate_indices = [
        index
        for index, member in enumerate(members)
        if member.cred.user_id != owner.user_id
    ]
    if pacer is not None:
        candidate_indices.sort(
            key=lambda index: pacer.remaining(members[index].cred.user_id),
            reverse=True,
        )
    sender_indices = candidate_indices[:senders]
    sender_set = set(sender_indices)

    def make_sender_callback(member: Member):
        uid = member.cred.user_id

        def on_bench_frame(
            frame_type: int, payload: object, received_at: float
        ) -> None:
            if frame_type == ws_pb2.FRAME_TYPE_PUSH_MESSAGE:
                if int(payload.conversation_id) != conv_id:
                    return
                tracker.record_push(
                    uid,
                    payload.client_msg_id,
                    received_at,
                    len(payload.content or ""),
                )
            elif frame_type == ws_pb2.FRAME_TYPE_PUSH_TIMELINE_CURSOR:
                if int(payload.conversation_id) != conv_id:
                    return
                tracker.record_cursor(uid, int(payload.message_id), received_at)
                _enqueue(member, pull_q)
            elif frame_type == ws_pb2.FRAME_TYPE_SERVER_ACK:
                if int(payload.status) != ws_pb2.ACK_STATUS_ACCEPTED:
                    tracker.record_ack_error()

        return on_bench_frame

    sender_conns: Dict[int, object] = {}
    conn_lock = threading.Lock()

    def connect_sender(index: int) -> None:
        member = members[index]
        ws = make_ws(
            args.ws_url,
            member.cred,
            bench_on_frame=make_sender_callback(member),
        )
        try:
            ws.connect()
        except Exception:
            return
        if ws.is_connected():
            try:
                if member.focused:
                    ws.send_focus_conversation(conv_id)
            except Exception:
                pass
            with conn_lock:
                sender_conns[index] = ws
                member.ws = ws

    receiver_items = [
        (index, members[index].cred, members[index].focused)
        for index in range(len(members))
        if index not in sender_set
    ]

    def on_pool_events(events: List[tuple]) -> None:
        for event in events:
            kind = event[0]
            if kind == EVENT_PUSH_MESSAGE:
                member = members[event[1]]
                tracker.record_push(
                    member.cred.user_id, event[2], event[4], event[3]
                )
            elif kind == EVENT_TIMELINE_CURSOR:
                member = members[event[1]]
                tracker.record_cursor(member.cred.user_id, event[2], event[3])
                _enqueue(member, pull_q)
            elif kind == EVENT_SERVER_ACK:
                if event[3] != ws_pb2.ACK_STATUS_ACCEPTED:
                    tracker.record_ack_error()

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
    sender_connected = [
        members[index] for index in sender_indices if index in sender_conns
    ]
    focused_receivers = sum(
        1 for index, ok in receiver_ready if ok and members[index].focused
    )
    res.connected = len(sender_connected) + connected_receivers
    res.focused = focused_receivers + sum(
        1 for member in sender_connected if member.focused
    )
    res.conv_id = conv_id
    res.no_pull = bool(args.no_pull)
    res.mode = (
        "cursor_pull" if res.focused >= args.threshold else "write_fanout"
    )
    if res.connected < 2:
        res.error = f"WS 连接不足: {res.connected}/{group_size}"
        pool.stop()
        for member in members:
            try:
                if member.ws:
                    member.ws.disconnect()
            except Exception:
                pass
            member.rest.close()
        return res

    if res.mode == "cursor_pull" and not args.no_pull:
        for _ in range(max(1, args.pull_workers)):
            thread = threading.Thread(
                target=_pull_worker,
                args=(tracker, conv_id, args, pull_q, stop),
                daemon=True,
            )
            thread.start()

    def refresh_focus() -> None:
        # FocusTTL 默认 120s，长阶段每 40s 重发 FOCUS_CONVERSATION 续约。
        # 接收端 worker 进程自己续约；这里只给主进程里的发送者连接续约。
        while not stop.wait(40.0):
            for index, ws in list(sender_conns.items()):
                if not members[index].focused:
                    continue
                try:
                    ws.send_focus_conversation(conv_id)
                except Exception:
                    pass

    threading.Thread(target=refresh_focus, daemon=True).start()

    time.sleep(args.warmup)

    active = [members[index] for index in sender_indices if index in sender_conns]
    if not active:
        res.error = "没有可用于发送的成员连接"
        stop.set()
        pool.stop()
        for member in members:
            try:
                if member.ws:
                    member.ws.disconnect()
            except Exception:
                pass
            member.rest.close()
        return res
    res.senders = len(active)
    tracker.set_self_uids([member.cred.user_id for member in active])
    bucket = TokenBucket(args.rps)
    send_t0 = time.time()
    seq = {"n": 0}
    seq_lock = threading.Lock()

    def sender_loop(index: int) -> None:
        member = active[index]
        for _ in range(messages):
            if pacer is not None:
                pacer.acquire(member.cred.user_id)
            wait = bucket.acquire()
            if wait > 0:
                time.sleep(wait)
            with seq_lock:
                seq["n"] += 1
                current = seq["n"]
            msg_id = str(uuid.uuid4())
            content = make_content(f"mx{index}", current, args.payload_bytes)
            tracker.record_send(msg_id, time.time())
            try:
                member.ws.send_message(
                    conv_id, content, "text", client_msg_id=msg_id
                )
            except Exception:
                tracker.mark_send_error(msg_id)

    threads = [
        threading.Thread(target=sender_loop, args=(index,), daemon=True)
        for index in range(len(active))
    ]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    send_t1 = time.time()

    expected = tracker.collect()["sent_ok"] * max(0, res.connected - res.senders)
    deadline = time.time() + args.settle
    while time.time() < deadline:
        summary = tracker.collect()
        if summary["visible_pairs"] >= expected:
            break
        time.sleep(0.2)
    pool.stop()
    summary = tracker.collect()
    res.sent = len(active) * messages
    res.sent_ok = summary["sent_ok"]
    res.send_errors = summary["send_errors"]
    res.ack_errors = summary["ack_errors"]
    res.expected_visible = expected
    res.visible_pairs = summary["visible_pairs"]
    res.visible_ratio = summary["visible_pairs"] / expected if expected else 0.0
    res.push_frames = summary["push_frames"]
    res.cursor_frames = summary["cursor_frames"]
    push_expected = summary["sent_ok"] * max(0, res.connected - res.senders)
    res.push_delivery_ratio = (
        (res.push_frames + res.cursor_frames) / push_expected
        if push_expected
        else 0.0
    )
    res.visible_ms = latency_stats(summary["visible_lats"])
    res.push_ms = latency_stats(summary["push_lats"] or summary["cursor_lats"])
    res.pull_ms = latency_stats(summary["pull_lats"])
    res.visible_histogram = histogram_counts(
        [sample * 1000 for sample in summary["visible_lats"]]
    )
    res.push_histogram = histogram_counts(
        [
            sample * 1000
            for sample in (summary["push_lats"] or summary["cursor_lats"])
        ]
    )
    res.pull_histogram = histogram_counts(
        [sample * 1000 for sample in summary["pull_lats"]]
    )
    res.pull_count = summary["pull_count"]
    res.pull_msgs = summary["pull_msgs"]
    res.pull_per_msg = (
        summary["pull_count"] / summary["sent_ok"] if summary["sent_ok"] else 0.0
    )
    denom = summary["sent_ok"] * max(0, res.connected - res.senders)
    res.pull_per_member_msg = summary["pull_count"] / denom if denom else 0.0
    res.pull_errors = summary["pull_errors"]
    res.visible_per_msg = dict(summary["visible_per_msg"])
    res.payload_bytes_total = summary["push_bytes"] + summary["pull_bytes"]
    res.bytes_per_member_msg = (
        res.payload_bytes_total / denom if denom else 0.0
    )
    res.send_duration_s = send_t1 - send_t0
    res.total_duration_s = time.time() - stage_t0
    res.msg_per_s = res.sent_ok / res.send_duration_s if res.send_duration_s > 0 else 0.0
    res.visible_per_s = (
        res.visible_pairs / res.send_duration_s if res.send_duration_s > 0 else 0.0
    )
    span = (
        summary["last_push"] - summary["first_send"]
        if summary["last_push"] > summary["first_send"]
        else res.send_duration_s
    )
    res.push_per_s = (
        (res.push_frames + res.cursor_frames) / span if span > 0 else 0.0
    )
    res.visible_per_send_s = res.visible_pairs / span if span > 0 else 0.0
    if pacer is not None:
        res.quota_wait_s = pacer.waited_s
        pacer.waited_s = 0.0

    stop.set()
    for member in members:
        try:
            if member.ws:
                member.ws.disconnect()
        except Exception:
            pass
        member.rest.close()
    if not args.keep_groups:
        try:
            dismiss_group(owner, args.base_url, conv_id)
        except Exception as exc:
            if not args.quiet:
                print(f"    ! 解散群 {conv_id} 失败: {exc}")
    return res


def print_stage(res: StageResult) -> None:
    if res.error:
        print(f"  x 群={res.group_size} 发送者={res.senders}: {res.error}")
        return
    visible = res.visible_ms
    push = res.push_ms
    pull = res.pull_ms
    mode = "游标拉取" if res.mode == "cursor_pull" else "写扩散  "
    focus_info = f"关注={res.focused:<5} "
    print(
        f"  群={res.group_size:<5} [{mode}] 在线={res.connected:<5} {focus_info}"
        f"可见率={res.visible_ratio:6.2%} "
        f"可见p50={fmt_ms(visible.get('p50', 0)):>8} p95={fmt_ms(visible.get('p95', 0)):>8} "
        f"p99={fmt_ms(visible.get('p99', 0)):>8} "
        f"推送p95={fmt_ms(push.get('p95', 0)):>8} "
        f"拉取p95={fmt_ms(pull.get('p95', 0)):>8} "
        f"拉取/成员·条={res.pull_per_member_msg:5.3f} "
        f"msg/s={res.msg_per_s:7.1f} 帧/s={res.push_per_s:8.1f} 可见/s={res.visible_per_send_s:9.1f}"
    )
    if res.pull_errors:
        print(f"      拉取错误: {res.pull_errors}")


def print_table(results: List[StageResult]) -> None:
    print()
    print("  " + "=" * 122)
    print(
        f"  {'群规模':>6} {'模式':>10} {'在线':>5} {'关注':>5} {'可见率':>8} "
        f"{'可见p50':>10} {'可见p95':>10} {'可见p99':>10} "
        f"{'推送p95':>10} {'拉取p95':>10} {'拉取/成员·条':>12} "
        f"{'msg/s':>8} {'推送帧/s':>10} {'可见/s':>10}"
    )
    print("  " + "-" * 122)
    for item in results:
        if item.error:
            print(f"  {item.group_size:>6}  失败: {item.error}")
            continue
        mode = "游标拉取" if item.mode == "cursor_pull" else "写扩散"
        print(
            f"  {item.group_size:>6} {mode:>10} {item.connected:>5} {item.focused:>5} "
            f"{item.visible_ratio:>7.2%} "
            f"{fmt_ms(item.visible_ms.get('p50', 0)):>10} "
            f"{fmt_ms(item.visible_ms.get('p95', 0)):>10} "
            f"{fmt_ms(item.visible_ms.get('p99', 0)):>10} "
            f"{fmt_ms(item.push_ms.get('p95', 0)):>10} "
            f"{fmt_ms(item.pull_ms.get('p95', 0)):>10} "
            f"{item.pull_per_member_msg:>8.3f} "
            f"{item.msg_per_s:>8.1f} {item.push_per_s:>10.1f} {item.visible_per_send_s:>10.1f}"
        )
    print("  " + "=" * 122)


def parse_int_list(text: str) -> List[int]:
    return sorted({int(part.strip()) for part in text.split(",") if part.strip()})


def main() -> None:
    parser = argparse.ArgumentParser(
        description="AIM 读写混合压测：游标推送 + 时间线拉取 vs 纯写扩散",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument(
        "--mode", choices=["group", "concurrency", "matrix"], default="group"
    )
    parser.add_argument("--group-sizes", type=str, default="10,49,50,100,200")
    parser.add_argument("--group-size", type=int, default=100)
    parser.add_argument("--concurrency", type=str, default="1,4,8")
    parser.add_argument("--senders", type=int, default=4)
    parser.add_argument("--messages", type=int, default=20)
    parser.add_argument(
        "--threshold",
        type=int,
        default=50,
        help="服务端 core.FocusFanoutThreshold；活跃关注设备数达到该值走游标模式",
    )
    parser.add_argument(
        "--focus-ratio",
        type=float,
        default=1.0,
        help="上报 FOCUS_CONVERSATION 的成员比例（0~1）；其余成员不关注，用于验证按活跃关注设备数判定",
    )
    parser.add_argument("--rps", type=float, default=0)
    parser.add_argument("--payload-bytes", type=int, default=64)
    parser.add_argument("--warmup", type=float, default=3.0)
    parser.add_argument("--settle", type=float, default=20.0)
    parser.add_argument("--sync-wait", type=float, default=5.0)
    parser.add_argument("--connect-workers", type=int, default=32)
    parser.add_argument("--pull-workers", type=int, default=16)
    parser.add_argument(
        "--recv-workers",
        type=int,
        default=0,
        help="接收端多进程 worker 数（0=按在线成员数自动选取，每进程约 40 个连接）",
    )
    parser.add_argument(
        "--no-pull",
        action="store_true",
        help="游标模式下不拉取时间线（诊断用：只看游标帧到达延迟）",
    )
    parser.add_argument("--pull-limit", type=int, default=50)
    parser.add_argument("--pull-debounce", type=float, default=0.02)
    parser.add_argument("--rate-limit-backoff", type=float, default=2.0)
    parser.add_argument("--user-quota", type=int, default=90)
    parser.add_argument("--stage-cooldown", type=float, default=0.0)
    parser.add_argument("--output", type=str, default="")
    parser.add_argument("--gateway", type=str, default="")
    parser.add_argument("--artifacts-root", type=str, default="")
    parser.add_argument("--keep-groups", action="store_true")
    parser.add_argument("--quiet", action="store_true")
    args = parser.parse_args()

    args.base_url, args.ws_url = resolve_urls(args.gateway)
    writer = BenchmarkArtifacts(
        "benchmark:mixed",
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
        f"\n  AIM 读写混合压测 -- mode={args.mode}, 阶段数={len(plan)}, "
        f"每发送者消息数={args.messages}, payload={args.payload_bytes}B, "
        f"阈值={args.threshold}, 关注比例={args.focus_ratio}"
    )
    print(
        "  注：可见/推送指标为端到端口径（含客户端接收解帧尾部）；接收端使用多进程 worker"
        f"（--recv-workers={args.recv_workers or 'auto'}），服务端推送上限见 Tempo"
        " gateway.rocketmq.push.consume span"
    )
    pool_t0 = time.perf_counter()
    print(f"  [1/2] 注册用户池（{max_group} 个）...")
    pool = build_user_pool(
        max_group,
        args.base_url,
        prefix="mixed",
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
    pacer = UserSendPacer(args.user_quota) if args.user_quota > 0 else None
    for index, (group_size, senders) in enumerate(plan, 1):
        print(
            f"\n  --- 阶段 {index}/{len(plan)}: 群规模={group_size}, 并发发送者={senders} ---"
        )
        res = run_stage(pool, group_size, senders, args.messages, args, pacer=pacer)
        results.append(res)
        writer.add_stage(
            f"stage {index}: group={group_size} senders={senders}",
            asdict(res),
            description=f"读写混合压测阶段 group={group_size} senders={senders}",
            checks=[
                {
                    "name": "stage_completed",
                    "passed": not bool(res.error),
                    "message": res.error or "stage completed",
                    "expected": "no error",
                    "actual": res.error or "ok",
                },
                {
                    "name": "visible_ratio",
                    "passed": (not res.error)
                    and res.expected_visible > 0
                    and res.visible_ratio >= 0.99,
                    "message": "消息可见率满足阈值",
                    "expected": ">= 0.99",
                    "actual": res.visible_ratio,
                    "evidence": {
                        "expected_visible": res.expected_visible,
                        "visible_pairs": res.visible_pairs,
                    },
                },
                {
                    "name": "no_send_errors",
                    "passed": (not res.error) and res.send_errors == 0,
                    "message": "无发送错误",
                    "expected": 0,
                    "actual": res.send_errors,
                },
                {
                    "name": "no_pull_errors",
                    "passed": (not res.error) and not res.pull_errors,
                    "message": "无时间线拉取错误",
                    "expected": {},
                    "actual": res.pull_errors,
                },
            ],
            metadata={
                "mode": args.mode,
                "group_size": group_size,
                "senders": senders,
                "messages_per_sender": args.messages,
                "payload_bytes": args.payload_bytes,
                "threshold": args.threshold,
                "focus_ratio": args.focus_ratio,
                "rps": args.rps,
                "gateway": args.base_url,
                "recv_workers": args.recv_workers,
                "measurement_note": "端到端指标含客户端接收解帧尾部；服务端推送上限见 Tempo gateway.rocketmq.push.consume span",
            },
            duration_ms=res.total_duration_s * 1000.0,
            error=res.error,
        )
        print_stage(res)
        if args.stage_cooldown > 0 and index < len(plan):
            time.sleep(args.stage_cooldown)
    print_table(results)
    if args.output:
        report = {
            "mode": args.mode,
            "config": {
                "threshold": args.threshold,
                "focus_ratio": args.focus_ratio,
                "recv_workers": args.recv_workers,
                "measurement_note": "端到端指标含客户端接收解帧尾部；服务端推送上限见 Tempo gateway.rocketmq.push.consume span",
                "messages_per_sender": args.messages,
                "rps": args.rps,
                "payload_bytes": args.payload_bytes,
                "warmup_s": args.warmup,
                "settle_s": args.settle,
                "pull_workers": args.pull_workers,
                "pull_limit": args.pull_limit,
                "pull_debounce_s": args.pull_debounce,
                "gateway": args.base_url,
            },
            "stages": [asdict(item) for item in results],
        }
        with open(args.output, "w", encoding="utf-8") as handle:
            json.dump(report, handle, indent=2, ensure_ascii=False)
        print(f"\n  报告已保存: {args.output}")
    paths = writer.finalize()
    print(f"  Artifacts: {paths['dir']}")


if __name__ == "__main__":
    main()
