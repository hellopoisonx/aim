#!/usr/bin/env python3
"""
AIM 写扩散（write fan-out）压测工具
====================================

用途：测量在当前“纯写扩散”推送机制下，**并发量** 与 **群规模** 达到什么量级时
性能出现明显下降（拐点 / knee point）。

被测链路（单网关节点）
----------------------
    发送方 WS SEND_MESSAGE
      → gateway → core（落库 + 投递事件 aim-message-transfer）
      → core DeliveryConsumer        (Concurrency = 1)
      → core 查会话成员，发布 1 条 aim-gateway-push（群聊携带 member_ids）
      → gateway PushConsumer         (Concurrency = 1，每节点独立消费组)
      → DeliverLocalMembers：按成员列表逐个查本地连接并写 WS 帧

即：一条群消息的写放大 ≈ 在线群成员数，且扇出在单节点内是串行的。
本脚本通过阶梯式放大「群规模」与「并发发送者数量」，找出延迟/送达率开始
劣化的拐点。

用法
----
  # 群规模扫描（固定 4 个并发发送者）
  python dev-tool/bench/fanout_bench.py --mode group \
      --group-sizes 10,50,100,200,500 --senders 4 --messages 20

  # 并发量扫描（固定 100 人群）
  python dev-tool/bench/fanout_bench.py --mode concurrency \
      --group-size 100 --concurrency 1,2,4,8,16 --messages 20

  # 二维矩阵扫描（每个群规模 × 每个并发档位）
  python dev-tool/bench/fanout_bench.py --mode matrix \
      --group-sizes 50,100,200 --concurrency 1,4,16 --messages 20 \
      --output fanout_report.json

指标
----
  delivery_ratio  送达率 = 实际收到推送数 / 期望推送数（期望 = 成功发送数 × (在线成员数-1)）
  latency_ms      单条投递延迟：发送方 send → 某个接收方收到 PUSH_MESSAGE
  fanout_ms       整条消息扇出延迟：发送方 send → 最后一个接收方收到
  msg_per_s       发送吞吐（条/秒）
  deliveries_per_s 投递吞吐（帧/秒），反映写扩散的实际扇出能力
"""

import argparse
import json
import os
import sys
import threading
import time
import uuid
from collections import defaultdict, deque
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field, asdict
from typing import Dict, List, Optional, Tuple

# 复用 e2e 的 REST/WS 客户端与 protobuf 编解码层
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "e2e"))

import aim_test  # noqa: E402
from aim_test import RESTClient, WSClient, TokenManager, ws_pb2  # noqa: E402

PASSWORD = "fanout123456"


# ===============================================================================
# 基础工具
# ===============================================================================

class MemToken(TokenManager):
    """不落盘的 TokenManager：压测用户量很大，避免并发写 .aim_state_*.json。"""

    def save(self):
        pass

    def clear(self):
        self.access_token = None
        self.refresh_token = None
        self.expires_at = 0
        self.user_id = 0
        self.device_id = ""


@dataclass
class UserCred:
    user_id: int
    access_token: str
    refresh_token: str
    expires_at: int
    device_id: str
    email: str

    def token(self) -> MemToken:
        return MemToken(
            access_token=self.access_token,
            refresh_token=self.refresh_token,
            expires_at=self.expires_at,
            user_id=self.user_id,
            device_id=self.device_id,
        )

    def rest(self) -> RESTClient:
        return RESTClient(token=self.token())


class TokenBucket:
    """全局令牌桶；rps <= 0 表示不限速。"""

    def __init__(self, rps: float):
        self._rps = rps
        self._tokens = 0.0
        self._last = time.monotonic()
        self._lock = threading.Lock()

    def acquire(self) -> float:
        if self._rps <= 0:
            return 0.0
        with self._lock:
            now = time.monotonic()
            capacity = max(1.0, self._rps * 0.5)
            self._tokens = min(capacity, self._tokens + (now - self._last) * self._rps)
            self._last = now
            if self._tokens >= 1.0:
                self._tokens -= 1.0
                return 0.0
            wait = (1.0 - self._tokens) / self._rps
            self._tokens = 0.0
            return wait


def percentile(sorted_vals: List[float], p: float) -> float:
    if not sorted_vals:
        return 0.0
    idx = int(len(sorted_vals) * p)
    return sorted_vals[min(idx, len(sorted_vals) - 1)]


def latency_stats(samples_s: List[float]) -> Dict[str, float]:
    if not samples_s:
        return {"min": 0.0, "avg": 0.0, "p50": 0.0, "p90": 0.0,
                "p95": 0.0, "p99": 0.0, "max": 0.0}
    vals = sorted(samples_s)
    n = len(vals)
    return {
        "min": vals[0] * 1000,
        "avg": (sum(vals) / n) * 1000,
        "p50": percentile(vals, 0.50) * 1000,
        "p90": percentile(vals, 0.90) * 1000,
        "p95": percentile(vals, 0.95) * 1000,
        "p99": percentile(vals, 0.99) * 1000,
        "max": vals[-1] * 1000,
    }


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


# ===============================================================================
# 指标采集
# ===============================================================================

class _Msg:
    __slots__ = ("t0", "lats", "ack_error")

    def __init__(self, t0: float):
        self.t0 = t0
        self.lats: List[float] = []
        self.ack_error: str = ""

class StageTracker:
    """按 client_msg_id 关联发送与接收，统计扇出延迟与送达率。

    使用分片锁降低高扇出（数百接收方 × 高消息速率）下的锁竞争。
    """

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

    def record_send(self, msg_id: str, t0: float):
        """发送前登记：必须先登记再发送，否则极快的推送会在登记前抵达而被丢弃。"""
        i = self._shard(msg_id)
        with self._locks[i]:
            self._msgs[i][msg_id] = _Msg(t0)
        with self._counter_lock:
            self.sent_ok += 1
            if self.first_send == 0.0:
                self.first_send = t0

    def mark_send_error(self, msg_id: str):
        """发送失败：撤销登记，避免把没发出去的消息算进期望投递数。"""
        i = self._shard(msg_id)
        removed = False
        with self._locks[i]:
            removed = self._msgs[i].pop(msg_id, None) is not None
        with self._counter_lock:
            if removed:
                self.sent_ok -= 1
            self.send_errors += 1
    def record_recv(self, msg_id: str, t: float):
        if not msg_id:
            return
        i = self._shard(msg_id)
        hit = False
        with self._locks[i]:
            msg = self._msgs[i].get(msg_id)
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

    def record_ack(self, msg_id: str, status: int, code: int):
        if not msg_id:
            return
        if status == ws_pb2.ACK_STATUS_ACCEPTED:
            return
        i = self._shard(msg_id)
        with self._locks[i]:
            msg = self._msgs[i].get(msg_id)
            if msg is not None:
                msg.ack_error = f"server_ack_{code}" if code else f"server_ack_status_{status}"
        with self._counter_lock:
            self.ack_errors += 1

    def collect(self) -> Tuple[int, int, List[float], List[float], Dict[str, int]]:
        """返回 (发送成功数, 收到推送数, 投递延迟样本, 整条扇出延迟样本, ack 错误分布)。"""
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


# ===============================================================================
# 用户池
# ===============================================================================

def build_user_pool(count: int, workers: int = 20, quiet: bool = False) -> List[UserCred]:
    """注册并登录 count 个用户，返回凭据列表。"""
    creds: List[UserCred] = []
    lock = threading.Lock()
    failures = {"n": 0}

    def one(_):
        email = f"fanout_{uuid.uuid4().hex[:10]}_{int(time.time() * 1000)}@aim.dev"
        client = RESTClient(token=MemToken())
        try:
            client.register(email, PASSWORD, f"FO_{email[:8]}")
            client.login(email, PASSWORD)
            cred = UserCred(
                user_id=client.token.user_id,
                access_token=client.token.access_token,
                refresh_token=client.token.refresh_token,
                expires_at=client.token.expires_at,
                device_id=client.token.device_id,
                email=email,
            )
            with lock:
                creds.append(cred)
        except Exception as e:  # 注册失败（限流/重复等）计入失败
            with lock:
                failures["n"] += 1
            if not quiet:
                print(f"    x 注册失败: {type(e).__name__}: {e}")

    with ThreadPoolExecutor(max_workers=max(1, min(workers, count))) as pool:
        list(pool.map(one, range(count)))

    if not quiet:
        print(f"  用户池: {len(creds)}/{count} 就绪")
    return creds


# ===============================================================================
# 单个压测阶段
# ===============================================================================

class UserSendPacer:
    """按用户维度限制发送速率，避免触发 gateway 的 per-(device,user) 限流。

    gateway 把 WS SEND_MESSAGE 也计入 REST 的滑动窗口配额（默认 100 次/60s），
    压测跨阶段复用同一批用户时很容易超限，导致建群/解散被 429 拒绝。
    """

    def __init__(self, quota: int, window: float = 60.0):
        self._quota = quota
        self._window = window
        self._lock = threading.Lock()
        self._hist: Dict[int, "deque"] = defaultdict(deque)
        self.waited_s = 0.0

    def _evict(self, uid: int, now: float):
        dq = self._hist[uid]
        while dq and now - dq[0] >= self._window:
            dq.popleft()

    def remaining(self, uid: int) -> int:
        if self._quota <= 0:
            return 1 << 30
        with self._lock:
            self._evict(uid, time.monotonic())
            return max(0, self._quota - len(self._hist[uid]))

    def acquire(self, uid: int):
        """阻塞到该用户本窗口还有配额为止，并占用一个名额。"""
        if self._quota <= 0:
            return
        while True:
            with self._lock:
                now = time.monotonic()
                self._evict(uid, now)
                dq = self._hist[uid]
                if len(dq) < self._quota:
                    dq.append(now)
                    return
                wait = self._window - (now - dq[0]) + 0.05
            time.sleep(min(wait, 5.0))
            with self._lock:
                self.waited_s += min(wait, 5.0)


def _create_group_with_retry(owner: UserCred, member_ids: List[int], name: str,
                             retries: int = 3, wait: float = 20.0) -> int:
    """建群遇到 42900 限流时等待重试，而不是让整个阶段失败。"""
    last: Optional[Exception] = None
    for _ in range(max(1, retries)):
        try:
            return owner.rest().create_group(member_ids, name)["conversation_id"]
        except Exception as e:
            last = e
            if getattr(e, "code", None) != 42900:
                raise
            time.sleep(wait)
    raise last  # type: ignore[misc]

def _make_handler(tracker: StageTracker):
    def on_frame(frame, payload):
        if payload is None:
            return
        t = time.time()
        if frame.type == ws_pb2.FRAME_TYPE_PUSH_MESSAGE:
            if getattr(payload, "conversation_id", 0) != tracker.conversation_id:
                return
            tracker.record_recv(getattr(payload, "client_msg_id", ""), t)
        elif frame.type == ws_pb2.FRAME_TYPE_SERVER_ACK:
            tracker.record_ack(getattr(payload, "client_msg_id", ""),
                               getattr(payload, "status", 0),
                               getattr(payload, "code", 0))
    return on_frame


def run_stage(pool: List[UserCred], group_size: int, senders: int,
              messages: int, args, pacer: Optional[UserSendPacer] = None) -> StageResult:
    res = StageResult(group_size=group_size, senders=senders,
                      messages_per_sender=messages, payload_bytes=args.payload_bytes)

    members = pool[:group_size]
    if len(members) < group_size:
        res.error = f"用户池不足: 需要 {group_size}，实际 {len(members)}"
        return res
    # owner 保留给建群/解散，不参与发送；群规模不足以容纳请求的并发数时按可用成员封顶
    senders = min(senders, group_size - 1)
    if senders < 1:
        res.error = f"群规模 {group_size} 太小，没有可用于发送的成员"
        return res

    owner = members[0]
    stage_t0 = time.time()

    # 1) 建群（写扩散的对象：一条消息扇出到全部成员）
    try:
        conv_id = _create_group_with_retry(
            owner,
            [m.user_id for m in members],
            f"fanout_{group_size}_{int(time.time())}",
        )
    except Exception as e:
        res.error = f"建群失败: {type(e).__name__}: {e}"
        return res
    tracker = StageTracker(conv_id)
    handler = _make_handler(tracker)

    # 2) 所有成员建立 WS 连接（全部在线，扇出才是满负荷）
    conns: List[Tuple[UserCred, WSClient]] = []
    conn_lock = threading.Lock()

    def connect(cred: UserCred):
        ws = WSClient(token=cred.token(), rest_client=cred.rest(),
                      reconnect_max_retries=0)
        ws.on_frame = handler
        ws.connect()
        if ws.is_connected():
            with conn_lock:
                conns.append((cred, ws))

    with ThreadPoolExecutor(max_workers=max(1, min(args.connect_workers, group_size))) as p:
        list(p.map(connect, members))

    res.connected = len(conns)
    if res.connected < 2:
        res.error = f"WS 连接不足: {res.connected}/{group_size}"
        for _, ws in conns:
            ws.disconnect()
        return res

    # 3) 预热：等待 presence 注册与消费位点稳定
    time.sleep(args.warmup)

    # 4) 发送阶段：senders 个并发发送者，各发 messages 条
    # owner 只做建群/解散，不参与发送；发送者优先选剩余配额多的成员，
    # 避免同一批用户跨阶段复用把 gateway 的 per-(device,user) 配额打满。
    candidates = [(c, w) for c, w in conns if c.user_id != owner.user_id]
    if pacer is not None:
        candidates.sort(key=lambda cw: pacer.remaining(cw[0].user_id), reverse=True)
    active_senders = candidates[:min(senders, len(candidates))]
    if not active_senders:
        res.error = "没有可用于发送的成员连接"
        for _, ws in conns:
            ws.disconnect()
        return res
    res.senders = len(active_senders)
    bucket = TokenBucket(args.rps)
    send_t0 = time.time()
    seq = {"n": 0}
    seq_lock = threading.Lock()

    def sender_loop(idx: int):
        cred, ws = active_senders[idx]
        for _ in range(messages):
            if pacer is not None:
                pacer.acquire(cred.user_id)
            wait = bucket.acquire()
            if wait > 0:
                time.sleep(wait)
            with seq_lock:
                seq["n"] += 1
                n = seq["n"]
            msg_id = str(uuid.uuid4())
            content = make_content(f"fo{idx}", n, args.payload_bytes)
            t0 = time.time()
            tracker.record_send(msg_id, t0)
            try:
                ws.send_message(conv_id, content, "text", client_msg_id=msg_id)
            except Exception:
                tracker.mark_send_error(msg_id)

    threads = [threading.Thread(target=sender_loop, args=(i,), daemon=True)
               for i in range(len(active_senders))]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    send_t1 = time.time()

    # 5) 收敛：等待尾随推送到齐（超时即视为丢失）
    expected_per_msg = max(0, res.connected - 1)
    deadline = time.time() + args.settle
    while time.time() < deadline:
        if tracker.sent_ok * expected_per_msg <= tracker.received:
            break
        time.sleep(0.2)
    # 6) 汇总
    sent_ok, received, delivery_lats, fanout_lats, ack_types = tracker.collect()
    res.sent = len(threads) * messages
    res.sent_ok = sent_ok
    res.send_errors = tracker.send_errors
    res.ack_errors = tracker.ack_errors
    res.expected_deliveries = sent_ok * expected_per_msg
    res.received = received
    res.lost = max(0, res.expected_deliveries - received)
    res.delivery_ratio = (received / res.expected_deliveries) if res.expected_deliveries else 0.0
    res.latency_ms = latency_stats(delivery_lats)
    res.fanout_ms = latency_stats(fanout_lats)
    res.send_duration_s = send_t1 - send_t0
    res.total_duration_s = time.time() - stage_t0
    res.msg_per_s = sent_ok / res.send_duration_s if res.send_duration_s > 0 else 0.0
    span = (tracker.last_recv - tracker.first_send) if tracker.last_recv > tracker.first_send else res.send_duration_s
    res.deliveries_per_s = received / span if span > 0 else 0.0
    res.unknown_pushes = tracker.unknown_pushes
    res.ack_error_types = ack_types
    if pacer is not None:
        res.quota_wait_s = pacer.waited_s
        pacer.waited_s = 0.0

    # 7) 清理：断连 + 可选解散群
    for _, ws in conns:
        try:
            ws.disconnect()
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
# 拐点判定
# ===============================================================================

def judge_stage(stage: StageResult, baseline: StageResult, knee_factor: float,
                min_delivery: float, max_error: float) -> List[str]:
    """对比基线判定单个阶段是否“明显下降”，返回命中的原因列表。

    判定条件（任一命中）：
      - 投递延迟 P95 > 基线 P95 × knee_factor
      - 送达率 < min_delivery
      - 发送错误率（send_errors + ack_errors）/ sent > max_error
    """
    reasons: List[str] = []

    base_p95 = baseline.latency_ms.get("p95", 0.0)
    p95 = stage.latency_ms.get("p95", 0.0)
    if base_p95 > 0 and p95 > base_p95 * knee_factor:
        reasons.append(f"投递P95 {fmt_ms(p95)} > 基线 {fmt_ms(base_p95)} × {knee_factor}")
    if stage.expected_deliveries > 0 and stage.delivery_ratio < min_delivery:
        reasons.append(f"送达率 {stage.delivery_ratio:.2%} < {min_delivery:.2%}")
    err_rate = ((stage.send_errors + stage.ack_errors) / stage.sent) if stage.sent else 0.0
    if err_rate > max_error:
        reasons.append(f"发送错误率 {err_rate:.2%} > {max_error:.2%}")

    stage.degraded = bool(reasons)
    stage.reasons = reasons
    return reasons

# ===============================================================================
# 报告
# ===============================================================================

def print_stage(res: StageResult):
    if res.error:
        print(f"  x 群={res.group_size} 发送者={res.senders}: {res.error}")
        return
    lat = res.latency_ms
    fan = res.fanout_ms
    flag = "  <== 明显下降" if res.degraded else ""
    print(f"  群={res.group_size:<5} 发送者={res.senders:<3} "
          f"在线={res.connected:<5} 送达={res.delivery_ratio:6.2%} "
          f"投递p50={fmt_ms(lat.get('p50', 0)):>8} p95={fmt_ms(lat.get('p95', 0)):>8} "
          f"p99={fmt_ms(lat.get('p99', 0)):>8} "
          f"扇出p95={fmt_ms(fan.get('p95', 0)):>8} "
          f"msg/s={res.msg_per_s:7.1f} 投递/s={res.deliveries_per_s:9.1f}{flag}")
    for r in res.reasons:
        print(f"      - {r}")


def print_table(results: List[StageResult]):
    print()
    print("  " + "=" * 118)
    print(f"  {'群规模':>6} {'并发':>4} {'在线':>5} {'送达率':>8} "
          f"{'投递p50':>10} {'投递p95':>10} {'投递p99':>10} "
          f"{'扇出p95':>10} {'msg/s':>8} {'投递/s':>10} {'判定':>8}")
    print("  " + "-" * 118)
    for r in results:
        if r.error:
            print(f"  {r.group_size:>6} {r.senders:>4}  失败: {r.error}")
            continue
        print(f"  {r.group_size:>6} {r.senders:>4} {r.connected:>5} {r.delivery_ratio:>7.2%} "
              f"{fmt_ms(r.latency_ms.get('p50', 0)):>10} "
              f"{fmt_ms(r.latency_ms.get('p95', 0)):>10} "
              f"{fmt_ms(r.latency_ms.get('p99', 0)):>10} "
              f"{fmt_ms(r.fanout_ms.get('p95', 0)):>10} "
              f"{r.msg_per_s:>8.1f} {r.deliveries_per_s:>10.1f} "
              f"{'下降' if r.degraded else '正常':>8}")
    print("  " + "=" * 118)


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
        description="AIM 写扩散（fan-out）压测：寻找并发量/群规模的性能拐点",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="""
示例:
  python fanout_bench.py --mode group --group-sizes 10,50,100,200 --senders 4
  python fanout_bench.py --mode concurrency --group-size 100 --concurrency 1,2,4,8,16
  python fanout_bench.py --mode matrix --group-sizes 50,100,200 --concurrency 1,4,16 \\
      --messages 20 --output fanout_report.json

注意:
  客户端本身是 Python 线程模型，单进程在线连接数过多（>1000）会成为瓶颈；
  测更大规模时请分区部署网关并分多个进程压测。
        """,
    )
    parser.add_argument("--mode", choices=["group", "concurrency", "matrix"], default="group",
                        help="扫描维度：group=群规模 / concurrency=并发发送者 / matrix=二维")
    parser.add_argument("--group-sizes", type=str, default="10,50,100,200",
                        help="群规模阶梯（group/matrix 模式）")
    parser.add_argument("--group-size", type=int, default=100,
                        help="固定群规模（concurrency 模式）")
    parser.add_argument("--concurrency", type=str, default="1,2,4,8,16",
                        help="并发发送者阶梯（concurrency/matrix 模式）")
    parser.add_argument("--senders", type=int, default=4,
                        help="固定并发发送者数（group 模式）")
    parser.add_argument("--messages", type=int, default=20,
                        help="每个发送者每个阶段发送的消息数")
    parser.add_argument("--rps", type=float, default=0,
                        help="全局发送速率上限（条/秒，0=不限）")
    parser.add_argument("--payload-bytes", type=int, default=64,
                        help="消息内容字节数（写扩散成本与 payload 大小成正比）")
    parser.add_argument("--warmup", type=float, default=3.0,
                        help="建连后预热秒数（等待 presence 注册）")
    parser.add_argument("--settle", type=float, default=15.0,
                        help="发送结束后等待尾随推送的秒数，超时记为丢失")
    parser.add_argument("--sync-wait", type=float, default=5.0,
                        help="注册完成后等待用户事件同步到 logic 库的秒数")
    parser.add_argument("--connect-workers", type=int, default=32,
                        help="并发建连线程数")
    parser.add_argument("--knee-factor", type=float, default=2.0,
                        help="拐点判定：投递P95 超过基线多少倍视为明显下降")
    parser.add_argument("--min-delivery", type=float, default=0.99,
                        help="拐点判定：送达率低于该值视为明显下降")
    parser.add_argument("--max-error", type=float, default=0.01,
                        help="拐点判定：发送错误率高于该值视为明显下降")
    parser.add_argument("--output", type=str, default="",
                        help="输出 JSON 报告路径")
    parser.add_argument("--gateway", type=str, default="",
                        help="gateway HTTP 地址（默认 http://127.0.0.1:8888）")
    parser.add_argument("--keep-groups", action="store_true",
                        help="压测结束后保留群（默认解散）")
    parser.add_argument("--user-quota", type=int, default=90,
                        help="每个用户每 60s 允许发送的消息数（gateway 限流为 100，留 10 余量；0=不节流）")
    parser.add_argument("--stage-cooldown", type=float, default=0.0,
                        help="阶段之间的冷却秒数（让限流窗口回落）")
    parser.add_argument("--quiet", action="store_true",
                        help="静默模式（屏蔽 WS 帧日志与注册失败明细）")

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

    print(f"\n  AIM 写扩散压测 -- mode={args.mode}, 阶段数={len(plan)}, "
          f"每发送者消息数={args.messages}, payload={args.payload_bytes}B"
          + (f", RPS={args.rps}" if args.rps > 0 else ""))

    print(f"  [1/2] 注册用户池（{max_group} 个）...")
    pool = build_user_pool(max_group, quiet=args.quiet)
    if len(pool) < 2:
        print("  x 用户池不足，无法继续（请确认 gateway 可访问）")
        return
    # 注册 → auth 库 → RocketMQ UserCreated → logic 库；建群前必须等同步完成
    if args.sync_wait > 0:
        print(f"  ... 等待用户事件同步到 logic 库（{args.sync_wait:.0f}s）...")
        time.sleep(args.sync_wait)

    print("  [2/2] 逐阶段压测...")
    results: List[StageResult] = []
    baselines: Dict[int, StageResult] = {}
    knees: List[Dict] = []

    pacer = UserSendPacer(args.user_quota) if args.user_quota > 0 else None

    for idx, (gs, senders) in enumerate(plan, 1):
        print(f"\n  --- 阶段 {idx}/{len(plan)}: 群规模={gs}, 并发发送者={senders} ---")
        res = run_stage(pool, gs, senders, args.messages, args, pacer=pacer)
        results.append(res)

        # 渐进判定：每个序列以自身负载最低的阶段为基线（matrix 模式按群规模分组）
        if not res.error:
            series_key = gs if args.mode == "matrix" else 0
            base = baselines.get(series_key)
            if base is None:
                baselines[series_key] = res
            else:
                judge_stage(res, base, args.knee_factor, args.min_delivery, args.max_error)
                if res.degraded and not any(k["series"] == series_key for k in knees):
                    knees.append({"series": series_key, "group_size": res.group_size,
                                  "senders": res.senders, "reasons": res.reasons})

        print_stage(res)
        if args.stage_cooldown > 0 and idx < len(plan):
            time.sleep(args.stage_cooldown)
    print_table(results)

    print("\n  结论:")
    if knees:
        for k in knees:
            print(f"    - 群规模 {k['group_size']} / 并发 {k['senders']} 时出现明显下降："
                  + "；".join(k["reasons"]))
    else:
        print("    - 在本次扫描范围内未出现明显下降（可继续放大 --group-sizes / --concurrency）")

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
                "gateway": aim_test.GATEWAY_HTTP,
            },
            "stages": [asdict(r) for r in results],
            "knees": knees,
        }
        with open(args.output, "w", encoding="utf-8") as f:
            json.dump(report, f, indent=2, ensure_ascii=False)
        print(f"\n  报告已保存: {args.output}")


if __name__ == "__main__":
    main()
