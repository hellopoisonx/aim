#!/usr/bin/env python3
"""AIM Benchmark Tool -- Load & Stress Testing (testsdk edition).

基于 dev-tool/testsdk 的 HTTP/WS 原语与指标引擎提供并发压测能力。

Usage:
  python dev-tool/bench/benchmark.py register --users 100
  python dev-tool/bench/benchmark.py login --users 100
  python dev-tool/bench/benchmark.py friend-chain --users 50
  python dev-tool/bench/benchmark.py presence --users 50
  python dev-tool/bench/benchmark.py ws-message --users 20 --messages-per-user 100
  python dev-tool/bench/benchmark.py mixed --users 50 --duration 30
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
from typing import Any, Dict, List

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from common import (  # noqa: E402
    PASSWORD,
    build_user_pool,
    create_conversation,
    make_http,
    make_ws,
    resolve_urls,
)

from pb import ws_pb2  # noqa: E402
from testsdk import (  # noqa: E402
    SKIP_METRICS,
    Account,
    BenchmarkArtifacts,
    LoadGenerator,
    MetricsCollector,
    MetricsSnapshot,
    RateLimiter,
    ReportPrinter,
    WsClient,
    WsConnectionError,
    ensure_api_ok,
    login_account,
    save_report,
)

QUIET = False


def _vprint(*args: Any, **kwargs: Any) -> None:
    if not QUIET:
        print(*args, **kwargs)


def _apply_quiet(quiet: bool) -> None:
    global QUIET
    QUIET = bool(quiet)
    if QUIET:
        import logging

        logging.getLogger("websocket").setLevel(logging.CRITICAL)
        logging.getLogger("urllib3").setLevel(logging.CRITICAL)
        logging.getLogger("requests").setLevel(logging.CRITICAL)


def _load_user_fixtures(path: str = "") -> List[dict]:
    if not path:
        path = os.path.join(
            os.path.dirname(os.path.abspath(__file__)), "..", "fixtures", "user.json"
        )
    if not os.path.exists(path):
        return []
    with open(path, "r", encoding="utf-8") as handle:
        return json.load(handle)


def _load_msg_fixtures(path: str = "") -> List[str]:
    if not path:
        path = os.path.join(
            os.path.dirname(os.path.abspath(__file__)), "..", "fixtures", "msg.txt"
        )
    if not os.path.exists(path):
        return []
    with open(path, "r", encoding="utf-8") as handle:
        return [line.rstrip("\n") for line in handle if line.strip()]


def _thread_http(base_url: str, timeout: float = 30.0):
    local = threading.local()

    def get():
        client = getattr(local, "client", None)
        if client is None:
            client = make_http(base_url, timeout=timeout)
            local.client = client
        return client

    def close() -> None:
        client = getattr(local, "client", None)
        if client is not None:
            client.close()
            local.client = None

    return get, close


def _unique_fixture_email(email: str, suffix: str) -> str:
    local, sep, domain = email.partition("@")
    return f"{local}_{suffix}@{domain}" if sep else f"{email}_{suffix}"


# ===============================================================================
# Scenario: Register
# ===============================================================================


class RegisterScenario:
    def __init__(
        self,
        users: int,
        rps: float = 0,
        ramp_up: float = 0,
        use_fixtures: bool = True,
        user_fixture_path: str = "",
        base_url: str = "",
        quiet: bool = False,
    ):
        self.users = users
        self.metrics = MetricsCollector()
        self.rate_limiter = RateLimiter(rps, ramp_up)
        self.use_fixtures = use_fixtures
        self.user_fixture_path = user_fixture_path
        self.base_url = base_url
        self.quiet = quiet

    def run(self) -> MetricsSnapshot:
        fixtures = _load_user_fixtures(self.user_fixture_path) if self.use_fixtures else []
        if fixtures:
            _vprint(f"  Loaded {len(fixtures)} user fixtures from user.json")
        elif self.use_fixtures:
            _vprint("  user.json not found, falling back to random generation")
        suffix = uuid.uuid4().hex[:6]
        index_lock = threading.Lock()
        fixture_index = {"value": 0}

        get_http, close_http = _thread_http(self.base_url)

        def register_one():
            with index_lock:
                if fixture_index["value"] < len(fixtures):
                    item = fixtures[fixture_index["value"]]
                    fixture_index["value"] += 1
                else:
                    item = None
            if item:
                email = _unique_fixture_email(item["email"], suffix)
                password = item["password"]
                username = item["username"]
            else:
                email = f"benchreg_{uuid.uuid4().hex[:8]}_{int(time.time()*1000)}@aim.dev"
                password = PASSWORD
                username = f"User_{email[:8]}"
            http = get_http()
            http.set_token(None)
            ensure_api_ok(
                http.post(
                    "/api/auth/register",
                    json={
                        "email": email,
                        "password": password,
                        "username": username,
                        "device_id": str(uuid.uuid4()),
                    },
                )
            )
            ensure_api_ok(
                http.post(
                    "/api/auth/login",
                    json={
                        "email": email,
                        "password": password,
                        "device_id": str(uuid.uuid4()),
                    },
                )
            )

        _vprint(
            f"\n  Scenario: Register -- {self.users} users"
            + (f", RPS={self.rate_limiter._target_rps}" if self.rate_limiter._target_rps > 0 else "")
            + (f", fixtures={'on' if fixtures and self.use_fixtures else 'off'}")
        )
        gen = LoadGenerator(
            self.metrics,
            self.rate_limiter,
            workers=min(self.users, 50),
            duration=0,
            verbose=False,
        )
        snap = gen.run(register_one, total_target=self.users, post_hook=close_http)
        _vprint(f"  Registered {snap.success} / {self.users} users")
        return snap


# ===============================================================================
# Scenario: Login
# ===============================================================================


class LoginScenario:
    def __init__(
        self,
        users: int,
        rps: float = 0,
        ramp_up: float = 0,
        pre_register: bool = True,
        base_url: str = "",
        use_fixtures: bool = True,
        quiet: bool = False,
    ):
        self.users = users
        self.pre_register = pre_register
        self.metrics = MetricsCollector()
        self.rate_limiter = RateLimiter(rps, ramp_up)
        self.base_url = base_url
        self.use_fixtures = use_fixtures
        self.quiet = quiet
        self._accounts: List[Account] = []

    def run(self) -> MetricsSnapshot:
        if self.pre_register:
            _vprint(f"\n  Pre-registering {self.users} users...")
            self._accounts = build_user_pool(
                self.users,
                self.base_url,
                prefix="benchlogin",
                quiet=self.quiet,
            )
        if not self._accounts:
            _vprint("  x No users available for login benchmark")
            return self.metrics.snapshot()

        accounts = self._accounts[: self.users]
        cursor = {"value": 0}
        lock = threading.Lock()
        get_http, close_http = _thread_http(self.base_url)

        def login_one():
            with lock:
                if cursor["value"] >= len(accounts):
                    return
                account = accounts[cursor["value"]]
                cursor["value"] += 1
            http = get_http()
            http.set_token(None)
            login_account(http, account.email, account.password)

        _vprint(
            f"\n  Scenario: Login -- {len(accounts)} users"
            + (f", RPS={self.rate_limiter._target_rps}" if self.rate_limiter._target_rps > 0 else "")
        )
        gen = LoadGenerator(
            self.metrics,
            self.rate_limiter,
            workers=min(len(accounts), 50),
            verbose=False,
        )
        return gen.run(login_one, total_target=len(accounts), post_hook=close_http)


# ===============================================================================
# Scenario: Friend Chain
# ===============================================================================


class FriendChainScenario:
    def __init__(
        self,
        users: int,
        rps: float = 0,
        ramp_up: float = 0,
        base_url: str = "",
        sync_wait: float = 5.0,
        quiet: bool = False,
    ):
        self.users = users
        self.metrics = MetricsCollector()
        self.rate_limiter = RateLimiter(rps, ramp_up)
        self.base_url = base_url
        self.sync_wait = sync_wait
        self.quiet = quiet

    def run(self) -> MetricsSnapshot:
        pairs = self.users // 2
        if pairs < 1:
            _vprint("  x Need at least 2 users for friend chain")
            return self.metrics.snapshot()
        _vprint(
            f"\n  Scenario: Friend Chain -- {pairs} pairs ({self.users} users)"
            + (f", RPS={self.rate_limiter._target_rps}" if self.rate_limiter._target_rps > 0 else "")
        )
        _vprint("  [1/3] Registering users...")
        accounts = build_user_pool(
            self.users, self.base_url, prefix="benchfc", quiet=self.quiet
        )
        if len(accounts) < 2:
            _vprint("  x Not enough users registered")
            return self.metrics.snapshot()
        if self.sync_wait > 0:
            _vprint(f"  ... Waiting for user sync ({self.sync_wait:.0f}s)...")
            time.sleep(self.sync_wait)

        get_http, close_http = _thread_http(self.base_url)
        merged = MetricsCollector()

        # [2/3] add friend
        cursor = {"value": 0}
        lock = threading.Lock()
        pair_count = len(accounts) // 2

        def send_request():
            with lock:
                if cursor["value"] >= pair_count:
                    return
                index = cursor["value"]
                cursor["value"] += 1
            alice = accounts[index * 2]
            bob = accounts[index * 2 + 1]
            http = get_http()
            http.set_token(alice)
            ensure_api_ok(http.post(f"/api/users/friends/{bob.user_id}"))

        _vprint("  [2/3] Sending friend requests...")
        gen = LoadGenerator(
            self.metrics, self.rate_limiter, workers=min(pair_count, 20), verbose=False
        )
        friend_snap = gen.run(
            send_request, total_target=pair_count, post_hook=close_http
        )

        # [3/3] accept friend
        cursor["value"] = 0

        def accept_request():
            with lock:
                if cursor["value"] >= pair_count:
                    return
                index = cursor["value"]
                cursor["value"] += 1
            alice = accounts[index * 2]
            bob = accounts[index * 2 + 1]
            http = get_http()
            http.set_token(bob)
            ensure_api_ok(http.post(f"/api/friends/accept/{alice.user_id}"))

        _vprint("  [3/3] Accepting friend requests...")
        gen2 = LoadGenerator(
            self.metrics, self.rate_limiter, workers=min(pair_count, 20), verbose=False
        )
        accept_snap = gen2.run(
            accept_request, total_target=pair_count, post_hook=close_http
        )
        merged.merge(friend_snap)
        merged.merge(accept_snap)
        return merged.snapshot()


# ===============================================================================
# Scenario: Presence
# ===============================================================================


class PresenceScenario:
    def __init__(
        self,
        users: int,
        rps: float = 0,
        ramp_up: float = 0,
        base_url: str = "",
        ws_url: str = "",
        sync_wait: float = 5.0,
        quiet: bool = False,
    ):
        self.users = users
        self.metrics = MetricsCollector()
        self.rate_limiter = RateLimiter(rps, ramp_up)
        self.base_url = base_url
        self.ws_url = ws_url
        self.sync_wait = sync_wait
        self.quiet = quiet

    def run(self) -> MetricsSnapshot:
        pairs = self.users // 2
        if pairs < 1:
            _vprint("  x Need at least 2 users for presence benchmark")
            return self.metrics.snapshot()
        _vprint(
            f"\n  Scenario: Presence -- {pairs} pairs ({self.users} users)"
            + (f", RPS={self.rate_limiter._target_rps}" if self.rate_limiter._target_rps > 0 else "")
        )
        _vprint("  [1/4] Registering users...")
        accounts = build_user_pool(
            self.users, self.base_url, prefix="benchpr", quiet=self.quiet
        )
        if len(accounts) < 2:
            _vprint("  x Not enough users registered")
            return self.metrics.snapshot()
        if self.sync_wait > 0:
            _vprint(f"  ... Waiting for user sync ({self.sync_wait:.0f}s)...")
            time.sleep(self.sync_wait)

        _vprint("  [2/4] Creating friend pairs...")
        from common import build_friend_pairs

        pair_list = build_friend_pairs(accounts, self.base_url)
        pair_count = len(pair_list)
        if pair_count < 1:
            _vprint("  x No friend pairs created")
            return self.metrics.snapshot()

        _vprint("  [3/4] Connecting receiver WS clients for online presence...")
        ws_clients: List[Any] = []
        for _, bob in pair_list:
            ws = make_ws(self.ws_url, bob)
            ws.connect()
            if ws.is_connected():
                ws_clients.append(ws)
        time.sleep(0.5)

        _vprint("  [4/4] Querying friends presence...")
        self.metrics.reset()
        cursor = {"value": 0}
        lock = threading.Lock()
        get_http, close_http = _thread_http(self.base_url)

        def query_presence():
            wait = self.rate_limiter.acquire()
            if wait > 0:
                time.sleep(wait)
            with lock:
                index = cursor["value"] % pair_count
                cursor["value"] += 1
            alice, _ = pair_list[index]
            http = get_http()
            http.set_token(alice)
            ensure_api_ok(http.get("/api/presence/friends"))

        gen = LoadGenerator(
            self.metrics,
            RateLimiter(0),
            workers=min(pair_count, 20),
            verbose=False,
        )
        snap = gen.run(query_presence, total_target=pair_count, post_hook=close_http)
        for ws in ws_clients:
            ws.disconnect()
        return snap


# ===============================================================================
# Scenario: WebSocket Message
# ===============================================================================


class WsMessageScenario:
    RECV_TIMEOUT = 30.0

    def __init__(
        self,
        users: int,
        messages_per_user: int = 100,
        rps: float = 0,
        ramp_up: float = 0,
        duration: float = 0,
        quiet: bool = False,
        use_fixtures: bool = True,
        msg_fixture_path: str = "",
        base_url: str = "",
        ws_url: str = "",
        sync_wait: float = 5.0,
    ):
        self.users = users
        self.messages_per_user = messages_per_user
        self.metrics = MetricsCollector()
        self.rate_limiter = RateLimiter(rps, ramp_up)
        self.duration = duration
        self.quiet = quiet
        self.use_fixtures = use_fixtures
        self.msg_fixture_path = msg_fixture_path
        self.base_url = base_url
        self.ws_url = ws_url
        self.sync_wait = sync_wait

    def run(self) -> MetricsSnapshot:
        pairs = self.users // 2
        if pairs < 1:
            _vprint("  x Need at least 2 users for WS benchmark")
            return self.metrics.snapshot()
        _vprint(
            f"\n  Scenario: WS Message (e2e) -- {pairs} pairs, "
            f"{self.messages_per_user} msgs/user"
            + (f", RPS={self.rate_limiter._target_rps}" if self.rate_limiter._target_rps > 0 else "")
        )
        _vprint("  [1/5] Registering & logging in...")
        accounts = build_user_pool(
            self.users, self.base_url, prefix="benchws", quiet=self.quiet
        )
        if len(accounts) < 2:
            _vprint("  x Not enough users registered")
            return self.metrics.snapshot()
        if self.sync_wait > 0:
            _vprint(f"  ... Waiting for user sync ({self.sync_wait:.0f}s)...")
            time.sleep(self.sync_wait)

        _vprint("  [2/5] Creating conversations...")
        conv_pairs: List[tuple[int, Account, Account]] = []
        pair_list = [
            (accounts[i * 2], accounts[i * 2 + 1])
            for i in range(min(pairs, len(accounts) // 2))
        ]
        for alice, bob in pair_list:
            try:
                conv_id = create_conversation(alice, self.base_url, [bob.user_id])
                conv_pairs.append((conv_id, alice, bob))
            except Exception as exc:
                _vprint(f"    x 创建会话失败: {type(exc).__name__}: {exc}")
        if not conv_pairs:
            _vprint("  x No conversations created")
            return self.metrics.snapshot()

        pending_sends: Dict[str, threading.Event] = {}
        send_times: Dict[str, float] = {}
        pending_results: Dict[str, str] = {}
        pending_lock = threading.Lock()
        timed_out_count = {"value": 0}

        _vprint("  [3/5] Connecting receiver WebSocket clients...")
        receivers: List[tuple[int, WsClient]] = []

        def make_receiver_handler():
            def on_frame(received):
                payload = received.payload
                if (
                    received.frame_type == ws_pb2.FRAME_TYPE_PUSH_MESSAGE
                    and payload is not None
                ):
                    msg_id = payload.client_msg_id
                    if msg_id:
                        recv_time = time.time()
                        with pending_lock:
                            t0 = send_times.get(msg_id)
                            evt = pending_sends.get(msg_id)
                            if evt is not None and msg_id not in pending_results:
                                pending_results[msg_id] = "received"
                        if t0 is not None and evt is not None:
                            self.metrics.record_success(recv_time - t0)
                            evt.set()
            return on_frame

        for conv_id, _, bob in conv_pairs:
            ws = make_ws(self.ws_url, bob, on_frame=make_receiver_handler())
            ws.connect()
            if ws.is_connected():
                receivers.append((conv_id, ws))
            else:
                _vprint("    x Receiver WS connection failed")
        active_conv_ids = {conv_id for conv_id, _ in receivers}
        _vprint(f"    {len(receivers)}/{len(conv_pairs)} receiver WS connections established")

        _vprint("  [4/5] Connecting sender WebSocket clients...")
        senders: List[tuple[int, WsClient]] = []

        def make_sender_handler():
            def on_frame(received):
                payload = received.payload
                if (
                    received.frame_type != ws_pb2.FRAME_TYPE_SERVER_ACK
                    or payload is None
                ):
                    return
                msg_id = payload.client_msg_id
                if not msg_id or payload.status == ws_pb2.ACK_STATUS_ACCEPTED:
                    return
                code = int(payload.code)
                status = int(payload.status)
                error_type = (
                    f"server_ack_{code}" if code else f"server_ack_status_{status}"
                )
                with pending_lock:
                    evt = pending_sends.get(msg_id)
                    if evt is not None and msg_id not in pending_results:
                        pending_results[msg_id] = error_type
                        evt.set()
            return on_frame

        for conv_id, alice, _ in conv_pairs:
            if conv_id not in active_conv_ids:
                continue
            ws = make_ws(self.ws_url, alice, on_frame=make_sender_handler())
            ws.connect()
            if ws.is_connected():
                senders.append((conv_id, ws))
            else:
                _vprint(f"    x Sender WS connection for conv {conv_id} failed")
        _vprint(f"    {len(senders)}/{len(conv_pairs)} sender WS connections established")
        if not senders:
            _vprint("  x No sender WS connections established")
            for _, ws in receivers:
                ws.disconnect()
            return self.metrics.snapshot()

        msg_fixtures = _load_msg_fixtures(self.msg_fixture_path) if self.use_fixtures else []
        if msg_fixtures:
            _vprint(f"  Loaded {len(msg_fixtures)} message fixtures from msg.txt")

        total_expected = len(senders) * self.messages_per_user
        _vprint(
            f"  [5/5] Sending messages ({total_expected} total, e2e latency)..."
        )
        self.metrics.reset()

        cursor = {"value": 0}
        index_lock = threading.Lock()
        reconnect_locks = [threading.Lock() for _ in senders]

        def send_one():
            with index_lock:
                if cursor["value"] >= total_expected:
                    return SKIP_METRICS
                cursor["value"] += 1
                current = cursor["value"]
            sender_index = (current - 1) % len(senders)
            conv_id, ws = senders[sender_index]
            content = (
                msg_fixtures[(current - 1) % len(msg_fixtures)]
                if msg_fixtures
                else f"bench_msg_{current}"
            )
            for attempt in range(3):
                client_msg_id = str(uuid.uuid4())
                evt = threading.Event()
                t0 = time.time()
                with pending_lock:
                    send_times[client_msg_id] = t0
                    pending_sends[client_msg_id] = evt
                try:
                    ws.send_message(
                        conv_id, content, "text", client_msg_id=client_msg_id
                    )
                except (WsConnectionError, RuntimeError):
                    with pending_lock:
                        send_times.pop(client_msg_id, None)
                        pending_sends.pop(client_msg_id, None)
                        pending_results.pop(client_msg_id, None)
                    if attempt >= 2:
                        self.metrics.record_error(time.time() - t0, "ws_disconnected")
                        return SKIP_METRICS
                    with reconnect_locks[sender_index]:
                        if not ws.is_connected():
                            ws.reconnect(max_retries=1)
                    continue

                if not evt.wait(timeout=self.RECV_TIMEOUT):
                    with pending_lock:
                        send_times.pop(client_msg_id, None)
                        pending_sends.pop(client_msg_id, None)
                        pending_results.pop(client_msg_id, None)
                    timed_out_count["value"] += 1
                    self.metrics.record_error(time.time() - t0, "recv_timeout")
                    return SKIP_METRICS

                with pending_lock:
                    result = pending_results.pop(client_msg_id, None)
                    send_times.pop(client_msg_id, None)
                    pending_sends.pop(client_msg_id, None)
                if result and result != "received":
                    self.metrics.record_error(time.time() - t0, result)
                return SKIP_METRICS
            return SKIP_METRICS

        gen = LoadGenerator(
            self.metrics,
            self.rate_limiter,
            workers=min(len(senders), 20),
            duration=self.duration,
            verbose=bool(QUIET),  # print final summary once when quiet
            progress=False,
        )
        gen.run(send_one, total_target=total_expected)

        with pending_lock:
            remaining = len(pending_sends)
            if remaining > 0:
                for mid in list(pending_sends.keys()):
                    t0 = send_times.pop(mid, time.time())
                    pending_results.pop(mid, None)
                    self.metrics.record_error(time.time() - t0, "orphaned")
                pending_sends.clear()
        if timed_out_count["value"] > 0 or remaining > 0:
            _vprint(
                f"  {timed_out_count['value']} timed out, {remaining} orphaned messages"
            )
        for _, ws in senders:
            ws.disconnect()
        for _, ws in receivers:
            ws.disconnect()
        return self.metrics.snapshot()


# ===============================================================================
# Scenario: Mixed (REST + WS)
# ===============================================================================


class MixedScenario:
    def __init__(
        self,
        users: int,
        duration: float = 30,
        rps: float = 0,
        ramp_up: float = 0,
        ws_ratio: float = 0.7,
        quiet: bool = False,
        base_url: str = "",
        ws_url: str = "",
        sync_wait: float = 5.0,
    ):
        self.users = users
        self.duration = duration
        self.rps = rps
        self.ramp_up = ramp_up
        self.ws_ratio = ws_ratio
        self.quiet = quiet
        self.metrics = MetricsCollector()
        self.base_url = base_url
        self.ws_url = ws_url
        self.sync_wait = sync_wait

    def run(self) -> MetricsSnapshot:
        pairs = self.users // 2
        if pairs < 1:
            pairs = 1
            self.users = 2
        _vprint(
            f"\n  Scenario: Mixed -- {self.users} users, {self.duration}s duration, "
            f"WS ratio={self.ws_ratio:.0%}"
        )
        _vprint("  [Setup] Registering users & creating conversations...")
        accounts = build_user_pool(
            self.users, self.base_url, prefix="benchmx", quiet=self.quiet
        )
        if len(accounts) < 2:
            _vprint("  x Not enough users registered")
            return self.metrics.snapshot()
        if self.sync_wait > 0:
            time.sleep(self.sync_wait)

        conv_pairs: List[tuple[int, Account, Account]] = []
        for i in range(min(pairs, len(accounts) // 2)):
            alice, bob = accounts[i * 2], accounts[i * 2 + 1]
            try:
                conv_id = create_conversation(alice, self.base_url, [bob.user_id])
                conv_pairs.append((conv_id, alice, bob))
            except Exception as exc:
                _vprint(f"    x 创建会话失败: {type(exc).__name__}: {exc}")
        if not conv_pairs:
            _vprint("  x No conversations created")
            return self.metrics.snapshot()

        _vprint("  [Setup] Connecting WebSocket clients...")
        ws_clients: List[tuple[int, WsClient]] = []
        for conv_id, alice, _ in conv_pairs:
            ws = make_ws(self.ws_url, alice)
            ws.connect()
            if ws.is_connected():
                ws_clients.append((conv_id, ws))
        _vprint(f"    {len(ws_clients)} WS connections established")
        if not ws_clients:
            return self.metrics.snapshot()

        _vprint(f"  [Run] Mixed workload for {self.duration}s...")
        self.metrics.reset()
        rate_limiter = RateLimiter(self.rps, self.ramp_up)
        counter = {"ws": 0, "rest": 0}
        counter_lock = threading.Lock()
        get_http, close_http = _thread_http(self.base_url)

        def mixed_task():
            wait = rate_limiter.acquire()
            if wait > 0:
                time.sleep(wait)
            with counter_lock:
                if random.random() < self.ws_ratio and ws_clients:
                    counter["ws"] += 1
                    index = counter["ws"] % len(ws_clients)
                    is_ws = True
                else:
                    counter["rest"] += 1
                    index = counter["rest"] % len(conv_pairs)
                    is_ws = False
            if is_ws:
                conv_id, ws = ws_clients[index]
                content = f"mx_{counter['ws']}"
                try:
                    ws.send_message(conv_id, content, "text")
                except (WsConnectionError, RuntimeError):
                    if not ws.reconnect(max_retries=1):
                        raise
                    ws.send_message(conv_id, content, "text")
            else:
                conv_id, alice, _ = conv_pairs[index]
                http = get_http()
                http.set_token(alice)
                op = counter["rest"] % 4
                if op == 0:
                    ensure_api_ok(http.get("/api/friends/me"))
                elif op == 1:
                    ensure_api_ok(http.get("/api/conversations"))
                elif op == 2:
                    ensure_api_ok(
                        http.get(
                            f"/api/conversations/history/{conv_id}",
                            params={"limit": 5},
                        )
                    )
                else:
                    ensure_api_ok(http.get("/api/presence/friends"))

        gen = LoadGenerator(
            self.metrics,
            rate_limiter,
            workers=min(len(ws_clients) + 5, 30),
            duration=self.duration,
            verbose=bool(QUIET),
            progress=False,
        )
        snap = gen.run(mixed_task, total_target=0, post_hook=close_http)
        for _, ws in ws_clients:
            ws.disconnect()
        return snap


# ===============================================================================
# CLI
# ===============================================================================


def _add_common_args(parser: argparse.ArgumentParser) -> None:
    parser.add_argument("--users", type=int, default=100, help="Number of concurrent users")
    parser.add_argument("--rps", type=float, default=0, help="Target requests per second")
    parser.add_argument("--duration", type=float, default=0, help="Duration in seconds")
    parser.add_argument("--ramp-up", type=float, default=0, help="Ramp-up time in seconds")
    parser.add_argument("--output", type=str, default="", help="Output JSON report path")
    parser.add_argument("--quiet", action="store_true", help="Suppress verbose output")
    parser.add_argument(
        "--no-fixtures",
        action="store_true",
        help="Disable fixture files (user.json/msg.txt)",
    )
    parser.add_argument("--gateway", type=str, default="", help="Gateway HTTP URL")
    parser.add_argument("--artifacts-root", type=str, default="", help="Artifacts root directory")


def _finish_benchmark(title, snap, args, base_url, extra=None):
    metadata = {
        "gateway": base_url,
        "users": getattr(args, "users", None),
        "rps": getattr(args, "rps", 0),
        "duration": getattr(args, "duration", 0),
        "ramp_up": getattr(args, "ramp_up", 0),
    }
    if extra:
        metadata.update(extra)
    writer = BenchmarkArtifacts(
        f"benchmark:{title}",
        artifacts_root=getattr(args, "artifacts_root", "") or None,
        verbose=False,
    )
    writer.add_stage(
        title,
        ReportPrinter.to_json(snap, title),
        description=f"AIM benchmark scenario: {title}",
        metadata=metadata,
    )
    paths = writer.finalize()
    if args.output:
        save_report(snap, args.output, title)
    print(f"  Artifacts: {paths['dir']}")


def cmd_register(args: argparse.Namespace) -> None:
    _apply_quiet(args.quiet)
    base_url, _ = resolve_urls(args.gateway)
    scenario = RegisterScenario(
        args.users,
        args.rps,
        args.ramp_up,
        use_fixtures=not args.no_fixtures,
        base_url=base_url,
        quiet=args.quiet,
    )
    snap = scenario.run()
    _finish_benchmark("register", snap, args, base_url)


def cmd_login(args: argparse.Namespace) -> None:
    _apply_quiet(args.quiet)
    base_url, _ = resolve_urls(args.gateway)
    scenario = LoginScenario(
        args.users,
        args.rps,
        args.ramp_up,
        base_url=base_url,
        use_fixtures=not args.no_fixtures,
        quiet=args.quiet,
    )
    snap = scenario.run()
    _finish_benchmark("login", snap, args, base_url)


def cmd_friend_chain(args: argparse.Namespace) -> None:
    _apply_quiet(args.quiet)
    base_url, _ = resolve_urls(args.gateway)
    scenario = FriendChainScenario(
        args.users,
        args.rps,
        args.ramp_up,
        base_url=base_url,
        quiet=args.quiet,
    )
    snap = scenario.run()
    _finish_benchmark("friend-chain", snap, args, base_url)


def cmd_presence(args: argparse.Namespace) -> None:
    _apply_quiet(args.quiet)
    base_url, ws_url = resolve_urls(args.gateway)
    scenario = PresenceScenario(
        args.users,
        args.rps,
        args.ramp_up,
        base_url=base_url,
        ws_url=ws_url,
        quiet=args.quiet,
    )
    snap = scenario.run()
    _finish_benchmark("presence", snap, args, base_url)


def cmd_ws_message(args: argparse.Namespace) -> None:
    _apply_quiet(args.quiet)
    base_url, ws_url = resolve_urls(args.gateway)
    scenario = WsMessageScenario(
        args.users,
        getattr(args, "messages_per_user", 100),
        args.rps,
        args.ramp_up,
        args.duration,
        quiet=args.quiet,
        use_fixtures=not args.no_fixtures,
        base_url=base_url,
        ws_url=ws_url,
    )
    snap = scenario.run()
    _finish_benchmark(
        "ws-message",
        snap,
        args,
        base_url,
        extra={"messages_per_user": getattr(args, "messages_per_user", 100)},
    )


def cmd_mixed(args: argparse.Namespace) -> None:
    _apply_quiet(args.quiet)
    base_url, ws_url = resolve_urls(args.gateway)
    scenario = MixedScenario(
        args.users,
        args.duration,
        args.rps,
        args.ramp_up,
        getattr(args, "ws_ratio", 0.7),
        quiet=args.quiet,
        base_url=base_url,
        ws_url=ws_url,
    )
    snap = scenario.run()
    _finish_benchmark(
        "mixed",
        snap,
        args,
        base_url,
        extra={"ws_ratio": getattr(args, "ws_ratio", 0.7)},
    )


def main() -> None:
    parser = argparse.ArgumentParser(
        description="AIM Benchmark Tool -- Load & Stress Testing (testsdk)",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="""
Examples:
  python benchmark.py register --users 100
  python benchmark.py register --users 500 --rps 50 --ramp-up 10
  python benchmark.py login --users 100
  python benchmark.py friend-chain --users 50
  python benchmark.py presence --users 50
  python benchmark.py ws-message --users 20 --messages-per-user 100
  python benchmark.py mixed --users 50 --duration 30
""",
    )
    sub = parser.add_subparsers(dest="command", help="Benchmark scenarios")

    p = sub.add_parser("register", help="Bulk user registration benchmark")
    _add_common_args(p)
    p = sub.add_parser("login", help="Bulk user login benchmark")
    _add_common_args(p)
    p = sub.add_parser("friend-chain", help="Friend chain benchmark")
    _add_common_args(p)
    p = sub.add_parser("presence", help="Friends presence benchmark")
    _add_common_args(p)
    p = sub.add_parser("ws-message", help="WebSocket message benchmark")
    _add_common_args(p)
    p.add_argument("--messages-per-user", type=int, default=100)
    p = sub.add_parser("mixed", help="Mixed REST + WS benchmark")
    _add_common_args(p)
    p.add_argument("--ws-ratio", type=float, default=0.7)

    args = parser.parse_args()
    if not args.command:
        parser.print_help()
        return
    commands = {
        "register": cmd_register,
        "login": cmd_login,
        "friend-chain": cmd_friend_chain,
        "presence": cmd_presence,
        "ws-message": cmd_ws_message,
        "mixed": cmd_mixed,
    }
    commands[args.command](args)


if __name__ == "__main__":
    main()
