#!/usr/bin/env python3
"""
AIM 读写混合（游标推送 + 时间线拉取）压测工具
============================================

用途：测量 core 改成「群聊读写混合投递」之后的性能表现，并与纯写扩散对照。

被测链路
--------
大群（成员数 >= core.GroupFanoutThreshold，默认 50）走游标模式：

    发送方 WS SEND_MESSAGE
      → gateway → core（落库 + aim-message-transfer）
      → logic 归档并分配每会话 seq，发布 aim-timeline-events
      → core TimelineConsumer → 发布只带 TimelineCursor 的 aim-gateway-push
      → gateway PushConsumer → 向成员推 FRAME_TYPE_PUSH_TIMELINE_CURSOR
      → 客户端按本地游标 GET /api/conversations/timeline/:id?after_cursor=N 拉正文

小群（成员数 < 阈值）与单聊仍是纯写扩散：

    → core DeliveryConsumer → aim-gateway-push（带正文）
      → gateway PushConsumer → 向成员推 FRAME_TYPE_PUSH_MESSAGE

脚本会为每个成员模拟真实客户端行为：收到游标帧后按游标前向拉时间线，
把「消息真正可见」作为统一口径的端到端指标，因此两种模式可以横向比较。

指标
----
  visible_ratio    可见率 = 成员看到消息的次数 / 期望次数（期望 = 成功发送数 × 在线成员数）
  visible_ms       可见延迟：send → 成员侧拿到消息正文（写扩散=收到推送；游标模式=拉取返回）
  push_ms          推送延迟：send → 成员侧收到推送帧（游标帧 or 正文帧）
  pull_ms          时间线拉取延迟（游标模式才有）
  pull_per_msg     每条消息引发的平均拉取次数（拉取放大倍数，>1 说明拉取被合并）
  payload_bytes    传递到成员侧的正文字节总量（写扩散=推送正文，游标模式=拉取返回）

用法
----
  # 群规模扫描（自动按阈值区分写扩散 / 游标模式）
  python dev-tool/bench/mixed_bench.py --mode group \
      --group-sizes 10,49,50,100,200 --senders 4 --messages 20

  # 固定群规模扫并发
  python dev-tool/bench/mixed_bench.py --mode concurrency \
      --group-size 200 --concurrency 1,4,8 --messages 20

  # A/B 对照：先用 --threshold 0 强制写扩散，再用 --threshold 50 走读写混合
  python dev-tool/bench/mixed_bench.py --mode group --group-sizes 200 \
      --senders 4 --messages 20 --threshold 0 --output fanout_baseline.json
  python dev-tool/bench/mixed_bench.py --mode group --group-sizes 200 \
      --senders 4 --messages 20 --threshold 50 --output mixed_report.json
"""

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
from dataclasses import dataclass, field, asdict
from typing import Dict, List, Optional, Tuple

# 复用 e2e 的 REST/WS 客户端与 protobuf 编解码层
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "e2e"))

import aim_test  # noqa: E402
from aim_test import RESTClient, WSClient, ws_pb2  # noqa: E402
from fanout_bench import (  # noqa: E402
    MemToken,
    TokenBucket,
    UserCred,
    UserSendPacer,
    build_user_pool,
    create_group_with_retry,
    fmt_ms,
    latency_stats,
    make_content,
)

PASSWORD = "fanout123456"


# ===============================================================================
# 采集器
# ===============================================================================

class MixedTracker:
    """按 client_msg_id 关联发送与「消息可见」，统计读写混合的统一口径指标。"""

    def __init__(self, conversation_id: int):
        self.conversation_id = conversation_id
        self._lock = threading.Lock()
        self._sent: Dict[str, float] = {}          # client_msg_id → 发送时刻
        self._visible: set = set()                 # (uid, client_msg_id)
        self._visible_lats: List[float] = []       # 可见延迟样本
        self._visible_per_msg: Dict[str, int] = defaultdict(int)
        self._push_lats: List[float] = []          # 推送帧到达延迟样本
        self._cursor_events: Dict[int, List[Tuple[int, float]]] = defaultdict(list)
        self._msg_to_client: Dict[int, str] = {}   # message_id → client_msg_id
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
        # 发送方自己的连接不会收到回显（gateway skipsSource），因此不计入可见期望
        self._self_uids: set = set()

    # -- 发送侧 ------------------------------------------------------------
    def record_send(self, client_msg_id: str, t0: float):
        with self._lock:
            self._sent[client_msg_id] = t0
            self._sent_ok += 1
            if self._first_send == 0.0:
                self._first_send = t0

    def mark_send_error(self, client_msg_id: str):
        with self._lock:
            self._sent.pop(client_msg_id, None)
            self._sent_ok -= 1
            self._send_errors += 1

    def set_self_uids(self, uids):
        with self._lock:
            self._self_uids = set(uids)

    def record_ack_error(self):
        with self._lock:
            self._ack_errors += 1

    def sent_times(self) -> Dict[str, float]:
        with self._lock:
            return dict(self._sent)

    # -- 推送侧 ------------------------------------------------------------
    def record_push(self, uid: int, client_msg_id: str, t: float, payload_bytes: int = 0):
        """写扩散模式：成员收到正文推送。"""
        with self._lock:
            self._push_frames += 1
            self._push_bytes += payload_bytes
            if t > self._last_push:
                self._last_push = t
            t0 = self._sent.get(client_msg_id)
            if t0 is not None:
                self._push_lats.append(t - t0)
                self._mark_visible_locked(client_msg_id, t, uid)

    def record_cursor(self, uid: int, message_id: int, t: float):
        """游标模式：成员收到时间线游标帧。"""
        with self._lock:
            self._cursor_frames += 1
            self._cursor_events[message_id].append((uid, t))
            if t > self._last_push:
                self._last_push = t

    # -- 拉取侧 ------------------------------------------------------------
    def record_pull(self, latency: float, messages: List[dict], uid: int, t: float):
        with self._lock:
            self._pull_count += 1
            self._pull_lats.append(latency)
            self._pull_msgs += len(messages)
            for m in messages:
                self._pull_bytes += len(m.get("content") or "")
                client_msg_id = m.get("client_msg_id") or ""
                mid = m.get("id") or 0
                if mid and client_msg_id:
                    self._msg_to_client[mid] = client_msg_id
                if client_msg_id:
                    self._mark_visible_locked(client_msg_id, t, uid)

    def _mark_visible_locked(self, client_msg_id: str, t: float, uid: int = -1):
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

    def record_pull_error(self, kind: str):
        with self._lock:
            self._pull_errors[kind] += 1

    # -- 汇总 --------------------------------------------------------------
    def collect(self) -> Dict:
        with self._lock:
            # 游标模式下，正文延迟统一按「拉取返回」计算；
            # 写扩散模式下按「收到推送」计算。两者都落在 _visible_lats。
            visible_lats = list(self._visible_lats)
            push_lats = list(self._push_lats)
            # 游标推送延迟：把游标帧的 message_id 关联到 client_msg_id 后计算
            cursor_lats: List[float] = []
            sent = dict(self._sent)
            for mid, events in self._cursor_events.items():
                client_msg_id = self._msg_to_client.get(mid)
                if not client_msg_id:
                    continue
                t0 = sent.get(client_msg_id)
                if t0 is None:
                    continue
                for _, t in events:
                    cursor_lats.append(t - t0)
            return {
                "sent_ok": self._sent_ok,
                "send_errors": self._send_errors,
                "ack_errors": self._ack_errors,
                "visible_pairs": len(self._visible),
                "visible_lats": visible_lats,
                "visible_per_msg": dict(self._visible_per_msg),
                "push_lats": push_lats,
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


# ===============================================================================
# 成员（模拟一个客户端）
# ===============================================================================

class Member:
    __slots__ = ("cred", "rest", "ws", "cursor", "dirty", "queued", "lock")

    def __init__(self, cred: UserCred):
        self.cred = cred
        self.rest = RESTClient(token=cred.token())
        self.ws: Optional[WSClient] = None
        self.cursor = 0
        self.dirty = False
        self.queued = False
        self.lock = threading.Lock()


def _enqueue(member: Member, pull_q: "queue.Queue"):
    """标记成员「有新消息」并排入拉取队列。

    dirty 与 queued 分开：拉取进行中到达的新游标只置 dirty，
    由当前拉取结束后再拉一次，避免在拉取读库之前到达的消息被漏掉。
    """
    with member.lock:
        member.dirty = True
        if member.queued:
            return
        member.queued = True
    pull_q.put(member)

def _pull_worker(tracker: MixedTracker, conv_id: int, args,
                 pull_q: "queue.Queue", stop: threading.Event):
    """拉取工作线程：收到游标后按本地游标前向拉取时间线。"""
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
                resp = member.rest.get_timeline(conv_id, after_cursor=cursor,
                                               limit=args.pull_limit)
            except Exception as e:
                kind = f"api_{getattr(e, 'code', 0)}" if getattr(e, "code", None) else type(e).__name__
                tracker.record_pull_error(kind)
                if getattr(e, "code", None) == 42900:
                    # 触发 gateway 限流：真实客户端会退避重试，这里同样退避后重排
                    time.sleep(args.rate_limit_backoff)
                    _enqueue(member, pull_q)
                break
            t1 = time.time()
            messages = resp.get("messages") or []
            tracker.record_pull(t1 - t0, messages, member.cred.user_id, t1)
            nxt = int(resp.get("next_cursor") or cursor)
            with member.lock:
                member.cursor = nxt
                need_more = member.dirty
            if resp.get("has_more") or need_more:
                continue
            break


# ===============================================================================
# 阶段结果
# ===============================================================================

@dataclass
class StageResult:
    group_size: int
    senders: int
    messages_per_sender: int
    payload_bytes: int
    mode: str = ""               # write_fanout / cursor_pull
    threshold: int = 0
    connected: int = 0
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


# ===============================================================================
# 单阶段执行
# ===============================================================================

def run_stage(pool: List[UserCred], group_size: int, senders: int,
              messages: int, args, pacer: Optional[UserSendPacer] = None) -> StageResult:
    res = StageResult(group_size=group_size, senders=senders,
                      messages_per_sender=messages, payload_bytes=args.payload_bytes,
                      threshold=args.threshold)

    members_creds = pool[:group_size]
    if len(members_creds) < group_size:
        res.error = f"用户池不足: 需要 {group_size}，实际 {len(members_creds)}"
        return res
    senders = min(senders, group_size - 1)
    if senders < 1:
        res.error = f"群规模 {group_size} 太小，没有可用于发送的成员"
        return res

    # 阈值以下的群继续走纯写扩散；达到阈值改为游标 + 拉取。
    res.mode = "cursor_pull" if group_size >= args.threshold else "write_fanout"

    owner = members_creds[0]
    stage_t0 = time.time()

    try:
        conv_id = create_group_with_retry(
            owner,
            [m.user_id for m in members_creds],
            f"mixed_{group_size}_{int(time.time())}",
        )
    except Exception as e:
        res.error = f"建群失败: {type(e).__name__}: {e}"
        return res

    tracker = MixedTracker(conv_id)
    pull_q: "queue.Queue" = queue.Queue()
    stop = threading.Event()

    def make_handler(member: Member):
        def on_frame(frame, payload):
            if payload is None:
                return
            t = time.time()
            if frame.type == ws_pb2.FRAME_TYPE_PUSH_MESSAGE:
                if getattr(payload, "conversation_id", 0) != conv_id:
                    return
                tracker.record_push(member.cred.user_id,
                                    getattr(payload, "client_msg_id", ""), t,
                                    len(getattr(payload, "content", "") or ""))
            elif frame.type == ws_pb2.FRAME_TYPE_PUSH_TIMELINE_CURSOR:
                if getattr(payload, "conversation_id", 0) != conv_id:
                    return
                tracker.record_cursor(member.cred.user_id,
                                      getattr(payload, "message_id", 0), t)
                _enqueue(member, pull_q)
            elif frame.type == ws_pb2.FRAME_TYPE_SERVER_ACK:
                if getattr(payload, "status", 0) != ws_pb2.ACK_STATUS_ACCEPTED:
                    tracker.record_ack_error()
        return on_frame

    # 1) 所有成员建立 WS 连接（满负荷扇出）
    members: List[Member] = [Member(c) for c in members_creds]
    conn_lock = threading.Lock()

    def connect(member: Member):
        ws = WSClient(token=member.cred.token(), rest_client=member.rest,
                      reconnect_max_retries=0)
        ws.on_frame = make_handler(member)
        ws.connect()
        if ws.is_connected():
            member.ws = ws
            with conn_lock:
                pass

    with ThreadPoolExecutor(max_workers=max(1, min(args.connect_workers, group_size))) as p:
        list(p.map(connect, members))

    connected = [m for m in members if m.ws is not None]
    res.connected = len(connected)
    if res.connected < 2:
        res.error = f"WS 连接不足: {res.connected}/{group_size}"
        for m in members:
            try:
                if m.ws:
                    m.ws.disconnect()
            except Exception:
                pass
        return res

    # 2) 拉取工作线程
    pull_threads = []
    if res.mode == "cursor_pull":
        for _ in range(max(1, args.pull_workers)):
            t = threading.Thread(target=_pull_worker,
                                 args=(tracker, conv_id, args, pull_q, stop),
                                 daemon=True)
            t.start()
            pull_threads.append(t)

    # 3) 预热：等待 presence 注册与消费位点稳定
    time.sleep(args.warmup)

    # 4) 发送
    candidates = [m for m in connected if m.cred.user_id != owner.user_id]
    if pacer is not None:
        candidates.sort(key=lambda m: pacer.remaining(m.cred.user_id), reverse=True)
    active = candidates[:min(senders, len(candidates))]
    if not active:
        res.error = "没有可用于发送的成员连接"
        stop.set()
        for m in members:
            try:
                if m.ws:
                    m.ws.disconnect()
            except Exception:
                pass
        return res
    res.senders = len(active)
    tracker.set_self_uids([m.cred.user_id for m in active])

    bucket = TokenBucket(args.rps)
    send_t0 = time.time()
    seq = {"n": 0}
    seq_lock = threading.Lock()

    def sender_loop(idx: int):
        member = active[idx]
        for _ in range(messages):
            if pacer is not None:
                pacer.acquire(member.cred.user_id)
            wait = bucket.acquire()
            if wait > 0:
                time.sleep(wait)
            with seq_lock:
                seq["n"] += 1
                n = seq["n"]
            msg_id = str(uuid.uuid4())
            content = make_content(f"mx{idx}", n, args.payload_bytes)
            tracker.record_send(msg_id, time.time())
            try:
                member.ws.send_message(conv_id, content, "text", client_msg_id=msg_id)
            except Exception:
                tracker.mark_send_error(msg_id)

    threads = [threading.Thread(target=sender_loop, args=(i,), daemon=True)
               for i in range(len(active))]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    send_t1 = time.time()

    # 5) 收敛：等待消息全部可见（游标模式下等待拉取完成）
    summary = tracker.collect()
    expected = summary["sent_ok"] * max(0, res.connected - res.senders)
    deadline = time.time() + args.settle
    while time.time() < deadline:
        summary = tracker.collect()
        if summary["visible_pairs"] >= expected:
            break
        time.sleep(0.2)

    # 6) 汇总
    summary = tracker.collect()
    res.sent = len(active) * messages
    res.sent_ok = summary["sent_ok"]
    res.send_errors = summary["send_errors"]
    res.ack_errors = summary["ack_errors"]
    res.expected_visible = expected
    res.visible_pairs = summary["visible_pairs"]
    res.visible_ratio = (summary["visible_pairs"] / expected) if expected else 0.0
    res.push_frames = summary["push_frames"]
    res.cursor_frames = summary["cursor_frames"]
    push_expected = summary["sent_ok"] * max(0, res.connected - res.senders)
    res.push_delivery_ratio = ((res.push_frames + res.cursor_frames) / push_expected) if push_expected else 0.0
    res.visible_ms = latency_stats(summary["visible_lats"])
    res.push_ms = latency_stats(summary["push_lats"] or summary["cursor_lats"])
    res.pull_ms = latency_stats(summary["pull_lats"])
    res.pull_count = summary["pull_count"]
    res.pull_msgs = summary["pull_msgs"]
    res.pull_per_msg = (summary["pull_count"] / summary["sent_ok"]) if summary["sent_ok"] else 0.0
    denom = summary["sent_ok"] * max(0, res.connected - res.senders)
    res.pull_per_member_msg = (summary["pull_count"] / denom) if denom else 0.0
    res.pull_errors = summary["pull_errors"]
    res.visible_per_msg = dict(summary["visible_per_msg"])
    res.payload_bytes_total = summary["push_bytes"] + summary["pull_bytes"]
    res.bytes_per_member_msg = (res.payload_bytes_total / denom) if denom else 0.0
    res.send_duration_s = send_t1 - send_t0
    res.total_duration_s = time.time() - stage_t0
    res.msg_per_s = res.sent_ok / res.send_duration_s if res.send_duration_s > 0 else 0.0
    res.visible_per_s = (res.visible_pairs / res.send_duration_s) if res.send_duration_s > 0 else 0.0
    # 与 fanout_bench 的 deliveries_per_s 同口径：收到最后一帧的时刻 - 首次发送
    span = summary["last_push"] - summary["first_send"] if summary["last_push"] > summary["first_send"] else res.send_duration_s
    res.push_per_s = ((res.push_frames + res.cursor_frames) / span) if span > 0 else 0.0
    res.visible_per_send_s = (res.visible_pairs / span) if span > 0 else 0.0
    if pacer is not None:
        res.quota_wait_s = pacer.waited_s
        pacer.waited_s = 0.0

    # 7) 清理
    stop.set()
    for m in members:
        try:
            if m.ws:
                m.ws.disconnect()
        except Exception:
            pass
    if not args.keep_groups:
        try:
            owner.rest().dismiss_group(conv_id)
        except Exception as e:
            if not args.quiet:
                print(f"    ! 解散群 {conv_id} 失败: {e}")

    return res


# ===============================================================================
# 报告
# ===============================================================================

def print_stage(res: StageResult):
    if res.error:
        print(f"  x 群={res.group_size} 发送者={res.senders}: {res.error}")
        return
    v = res.visible_ms
    p = res.push_ms
    pl = res.pull_ms
    mode = "游标拉取" if res.mode == "cursor_pull" else "写扩散  "
    print(f"  群={res.group_size:<5} [{mode}] 在线={res.connected:<5} "
          f"可见率={res.visible_ratio:6.2%} "
          f"可见p50={fmt_ms(v.get('p50', 0)):>8} p95={fmt_ms(v.get('p95', 0)):>8} "
          f"p99={fmt_ms(v.get('p99', 0)):>8} "
          f"推送p95={fmt_ms(p.get('p95', 0)):>8} "
          f"拉取p95={fmt_ms(pl.get('p95', 0)):>8} "
          f"拉取/成员·条={res.pull_per_member_msg:5.3f} "
          f"msg/s={res.msg_per_s:7.1f} 帧/s={res.push_per_s:8.1f} 可见/s={res.visible_per_send_s:9.1f}")
    if res.pull_errors:
        print(f"      拉取错误: {res.pull_errors}")


def print_table(results: List[StageResult]):
    print()
    print("  " + "=" * 122)
    print(f"  {'群规模':>6} {'模式':>10} {'在线':>5} {'可见率':>8} "
          f"{'可见p50':>10} {'可见p95':>10} {'可见p99':>10} "
          f"{'推送p95':>10} {'拉取p95':>10} {'拉取/成员·条':>12} "
          f"{'msg/s':>8} {'推送帧/s':>10} {'可见/s':>10}")
    print("  " + "-" * 122)
    for r in results:
        if r.error:
            print(f"  {r.group_size:>6}  失败: {r.error}")
            continue
        mode = "游标拉取" if r.mode == "cursor_pull" else "写扩散"
        print(f"  {r.group_size:>6} {mode:>10} {r.connected:>5} {r.visible_ratio:>7.2%} "
              f"{fmt_ms(r.visible_ms.get('p50', 0)):>10} "
              f"{fmt_ms(r.visible_ms.get('p95', 0)):>10} "
              f"{fmt_ms(r.visible_ms.get('p99', 0)):>10} "
              f"{fmt_ms(r.push_ms.get('p95', 0)):>10} "
              f"{fmt_ms(r.pull_ms.get('p95', 0)):>10} "
              f"{r.pull_per_member_msg:>8.3f} "
              f"{r.msg_per_s:>8.1f} {r.push_per_s:>10.1f} {r.visible_per_send_s:>10.1f}")
    print("  " + "=" * 122)


# ===============================================================================
# CLI
# ===============================================================================

def parse_int_list(text: str) -> List[int]:
    vals = []
    for part in text.split(","):
        part = part.strip()
        if part:
            vals.append(int(part))
    return sorted(set(vals))


def main():
    parser = argparse.ArgumentParser(
        description="AIM 读写混合压测：游标推送 + 时间线拉取 vs 纯写扩散",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="""
示例:
  python mixed_bench.py --mode group --group-sizes 10,49,50,100,200 --senders 4
  python mixed_bench.py --mode concurrency --group-size 200 --concurrency 1,4,8
  python mixed_bench.py --mode group --group-sizes 200 --senders 4 --threshold 0 \\
      --output fanout_baseline.json

注意:
  --threshold 必须与服务端 core.GroupFanoutThreshold 一致，否则模式判定会错；
  阈值以下走写扩散、达到阈值走游标拉取。
        """,
    )
    parser.add_argument("--mode", choices=["group", "concurrency", "matrix"], default="group")
    parser.add_argument("--group-sizes", type=str, default="10,49,50,100,200")
    parser.add_argument("--group-size", type=int, default=100)
    parser.add_argument("--concurrency", type=str, default="1,4,8")
    parser.add_argument("--senders", type=int, default=4)
    parser.add_argument("--messages", type=int, default=20)
    parser.add_argument("--threshold", type=int, default=50,
                        help="服务端 core.GroupFanoutThreshold；群规模达到该值走游标模式")
    parser.add_argument("--rps", type=float, default=0)
    parser.add_argument("--payload-bytes", type=int, default=64)
    parser.add_argument("--warmup", type=float, default=3.0)
    parser.add_argument("--settle", type=float, default=20.0)
    parser.add_argument("--sync-wait", type=float, default=5.0)
    parser.add_argument("--connect-workers", type=int, default=32)
    parser.add_argument("--pull-workers", type=int, default=16,
                        help="时间线拉取工作线程数（客户端并发拉取上限）")
    parser.add_argument("--pull-limit", type=int, default=50,
                        help="单次拉取的消息条数上限")
    parser.add_argument("--pull-debounce", type=float, default=0.02,
                        help="收到游标后的合并等待秒数（客户端防抖）")
    parser.add_argument("--rate-limit-backoff", type=float, default=2.0,
                        help="拉取被 gateway 限流后的退避秒数")
    parser.add_argument("--user-quota", type=int, default=90,
                        help="每个用户每 60s 允许发送的消息数（0=不节流）")
    parser.add_argument("--stage-cooldown", type=float, default=0.0)
    parser.add_argument("--output", type=str, default="")
    parser.add_argument("--gateway", type=str, default="")
    parser.add_argument("--keep-groups", action="store_true")
    parser.add_argument("--quiet", action="store_true")

    args = parser.parse_args()

    if args.gateway:
        aim_test.GATEWAY_HTTP = args.gateway
        aim_test.GATEWAY_WS = args.gateway.replace("http://", "ws://") + "/ws"

    aim_test.set_verbose(not args.quiet)

    group_sizes = parse_int_list(args.group_sizes)
    concurrency = parse_int_list(args.concurrency)

    if args.mode == "group":
        plan = [(gs, args.senders) for gs in group_sizes]
        max_group = max(group_sizes) if group_sizes else args.group_size
    elif args.mode == "concurrency":
        plan = [(args.group_size, c) for c in concurrency]
        max_group = args.group_size
    else:
        plan = [(gs, c) for gs in group_sizes for c in concurrency]
        max_group = max(group_sizes) if group_sizes else args.group_size

    if not plan:
        print("  x 没有可执行的阶段，请检查 --group-sizes / --concurrency")
        return

    print(f"\n  AIM 读写混合压测 -- mode={args.mode}, 阶段数={len(plan)}, "
          f"每发送者消息数={args.messages}, payload={args.payload_bytes}B, "
          f"阈值={args.threshold}")

    print(f"  [1/2] 注册用户池（{max_group} 个）...")
    pool = build_user_pool(max_group, quiet=args.quiet)
    if len(pool) < 2:
        print("  x 用户池不足，无法继续（请确认 gateway 可访问）")
        return
    if args.sync_wait > 0:
        print(f"  ... 等待用户事件同步到 logic 库（{args.sync_wait:.0f}s）...")
        time.sleep(args.sync_wait)

    print("  [2/2] 逐阶段压测...")
    results: List[StageResult] = []
    pacer = UserSendPacer(args.user_quota) if args.user_quota > 0 else None

    for idx, (gs, senders) in enumerate(plan, 1):
        print(f"\n  --- 阶段 {idx}/{len(plan)}: 群规模={gs}, 并发发送者={senders} ---")
        res = run_stage(pool, gs, senders, args.messages, args, pacer=pacer)
        results.append(res)
        print_stage(res)
        if args.stage_cooldown > 0 and idx < len(plan):
            time.sleep(args.stage_cooldown)

    print_table(results)

    if args.output:
        report = {
            "mode": args.mode,
            "config": {
                "threshold": args.threshold,
                "messages_per_sender": args.messages,
                "rps": args.rps,
                "payload_bytes": args.payload_bytes,
                "warmup_s": args.warmup,
                "settle_s": args.settle,
                "pull_workers": args.pull_workers,
                "pull_limit": args.pull_limit,
                "pull_debounce_s": args.pull_debounce,
                "gateway": aim_test.GATEWAY_HTTP,
            },
            "stages": [asdict(r) for r in results],
        }
        with open(args.output, "w", encoding="utf-8") as f:
            json.dump(report, f, indent=2, ensure_ascii=False)
        print(f"\n  报告已保存: {args.output}")


if __name__ == "__main__":
    main()
