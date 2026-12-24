#!/usr/bin/env python3
"""AIM Gateway 限流验收测试（基于 dev-tool/testsdk）。

验证 plan 中的 5 个限流行为，每个场景使用独立的新用户池，避免滑动窗口互相污染：

  T1 rest    — REST 限流（Auth, RateLimit 中间件）
  T2 ws      — WS SEND_MESSAGE 限流（与 REST 共享用户配额桶）
  T3 openapi — OpenAPI 凭证写消息限流（独立凭证桶）
  T4 share   — WS 用尽 quota 后 REST 紧接全 429（共享桶强证）
  T5 opcode  — WS 桶耗尽后 TYPING/HEARTBEAT/READ_RECEIPT/ACK 不受限

用法::

    dev-tool/.venv/bin/python dev-tool/e2e/rl_smoke.py all
    dev-tool/.venv/bin/python dev-tool/e2e/rl_smoke.py t1

所有运行都会写入 ``test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html}``。
"""

from __future__ import annotations

import argparse
import os
import sys
import threading
import time
import uuid

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from pb import ws_pb2  # noqa: E402
from testsdk import (  # noqa: E402
    Account,
    HttpClient,
    SDKConfig,
    TestContext,
    TestRun,
)

PASSWORD = "Password123"


def _ok(case, response, label: str):
    case.status(response, 200, message=f"{label}: HTTP 状态")
    case.api_ok(response, message=f"{label}: API 成功信封")
    return response.data


def _connect_ws(ctx, account: Account, timeout: float):
    ws = ctx.ws(
        token=account,
        timeout=timeout,
        trace_frames=True,
        heartbeat_interval=0.0,
    )
    ws.connect()
    return ws


def _register_pair(auth_http: HttpClient, case, prefix: str, suffix: str):
    accounts = {}
    for role in ("alice", "bob"):
        email = f"{prefix}_{role}_{suffix}@aim.dev"
        username = f"{prefix}_{role}_{suffix}"
        resp = auth_http.post(
            "/api/auth/register",
            json={
                "email": email,
                "password": PASSWORD,
                "username": username,
                "device_id": str(uuid.uuid4()),
            },
        )
        _ok(case, resp, f"register {prefix} {role}")
        login = auth_http.post(
            "/api/auth/login",
            json={
                "email": email,
                "password": PASSWORD,
                "device_id": str(uuid.uuid4()),
            },
        )
        data = _ok(case, login, f"login {prefix} {role}")
        accounts[role] = Account(
            email=email,
            password=PASSWORD,
            username=username,
            access_token=str(data["access_token"]),
            refresh_token=str(data["refresh_token"]),
            expires_at=int(data["expires_at"]),
            user_id=int(data["user_id"]),
            device_id=str(uuid.uuid4()),
        )
    return accounts["alice"], accounts["bob"]


def _make_conversation(case, http: HttpClient, peer_id: int) -> int:
    resp = http.post(
        "/api/conversations",
        json={"conversation_type": "direct", "member_ids": [peer_id]},
    )
    data = _ok(case, resp, "创建测试会话")
    return int(data["conversation_id"])


def _ws_ack_collector(ws):
    """Collect SERVER_ACK payloads in the background until stopped."""

    lock = threading.Lock()
    acks: list[dict] = []

    def on_frame(received):
        if received.frame_type != ws_pb2.FRAME_TYPE_SERVER_ACK:
            return
        payload = received.payload
        if payload is None:
            return
        with lock:
            acks.append(
                {
                    "ack_seq": int(payload.ack_seq),
                    "status": int(payload.status),
                    "code": int(payload.code),
                    "msg": payload.msg,
                }
            )

    ws.on_frame = on_frame

    def wait_for(count: int, timeout: float = 15.0) -> list[dict]:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            with lock:
                if len(acks) >= count:
                    return list(acks)
            time.sleep(0.05)
        with lock:
            return list(acks)

    def clear() -> None:
        with lock:
            acks.clear()

    return wait_for, clear


def _send_ws_message(ws, conversation_id: int, content: str) -> int:
    payload = ws_pb2.SendMessagePayload()
    payload.conversation_id = int(conversation_id)
    payload.message_type = "text"
    payload.content = content
    payload.client_msg_id = str(uuid.uuid4())
    return ws.send_frame(ws_pb2.FRAME_TYPE_SEND_MESSAGE, payload)


def main() -> int:
    parser = argparse.ArgumentParser(
        description="AIM Gateway 限流验收测试（基于 testsdk）",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=__doc__,
    )
    parser.add_argument(
        "test",
        choices=["t1", "t2", "t3", "t4", "t5", "all"],
        nargs="?",
        default="all",
        help="要跑的测试（默认 all）",
    )
    parser.add_argument("--quota-window", type=int, default=60, help="限流窗口秒数（仅展示用）")
    parser.add_argument("--max-requests", type=int, default=100, help="每用户窗口配额")
    parser.add_argument("--burst", type=int, default=130, help="触发限流的突发请求数")
    parser.add_argument("--opcode-requests", type=int, default=30, help="T5 每种 opcode 发送数")
    parser.add_argument("--wait-users", type=float, default=4.0, help="等待用户事件同步秒数")
    parser.add_argument("--ws-timeout", type=float, default=15.0, help="WS 帧等待超时秒数")
    parser.add_argument("--gateway", default="", help="gateway HTTP 地址")
    parser.add_argument("--artifacts-root", default="", help="产物根目录")
    # Backward-compatible flags from the legacy script (fresh users make them no-ops).
    parser.add_argument("--no-reset", action="store_true", help=argparse.SUPPRESS)
    parser.add_argument("--setup", action="store_true", help=argparse.SUPPRESS)
    args = parser.parse_args()

    config = SDKConfig.from_env()
    if args.gateway:
        config.base_url = args.gateway.rstrip("/")
        config.ws_url = (
            args.gateway.replace("http://", "ws://")
            .replace("https://", "wss://")
            .rstrip("/")
            + "/ws"
        )
    if args.artifacts_root:
        config.artifacts_root = args.artifacts_root
    config.timeout = max(config.timeout, args.ws_timeout)

    selected = ["t1", "t2", "t3", "t4", "t5"] if args.test == "all" else [args.test]
    max_requests = args.max_requests
    burst = max(args.burst, max_requests + 20)
    opcode_requests = args.opcode_requests
    suffix = uuid.uuid4().hex[:8]
    env: dict = {}

    with TestRun(name="aim-rl-smoke", config=config) as run:
        with TestContext(run, config) as ctx:
            auth_http = ctx.http(name="auth")

            # ── Provision fresh users for all selected scenarios ───────
            with ctx.case("setup: 注册独立用户池") as case:
                for tag in selected:
                    prefix = f"rl{tag}"
                    alice, bob = _register_pair(auth_http, case, prefix, suffix)
                    env[tag] = {
                        "alice": alice,
                        "bob": bob,
                        "alice_http": ctx.http(token=alice, name=f"{tag}-alice"),
                        "bob_http": ctx.http(token=bob, name=f"{tag}-bob"),
                    }
                if args.wait_users > 0:
                    time.sleep(args.wait_users)

            def want(tag: str) -> bool:
                return tag in selected

            # ── T1: REST 限流 ──────────────────────────────────────────
            if want("t1"):
                with ctx.case("T1 REST 限流（Auth, RateLimit 中间件）") as case:
                    http = env["t1"]["alice_http"]
                    codes: dict = {}
                    for _ in range(burst):
                        resp = http.get("/api/presence/friends")
                        code = resp.api_code
                        codes[code] = codes.get(code, 0) + 1
                    ok = int(codes.get(0, 0))
                    rate_limited = int(codes.get(42900, 0))
                    case.check(
                        ok <= max_requests,
                        message="通过数不应超过窗口配额",
                        expected=f"<= {max_requests}",
                        actual=ok,
                        evidence={"code_distribution": codes},
                    )
                    case.check(
                        rate_limited >= 20,
                        message="应出现 42900 限流",
                        expected=">= 20",
                        actual=rate_limited,
                        evidence={"code_distribution": codes},
                    )
                    case.equal(
                        sum(int(v) for v in codes.values()),
                        burst,
                        "请求总数应等于突发数",
                    )

            # ── T2: WS SEND_MESSAGE 限流 ───────────────────────────────
            if want("t2"):
                with ctx.case("T2 WS SEND_MESSAGE 限流（与 REST 共享桶）") as case:
                    data = env["t2"]
                    conv_id = _make_conversation(
                        case, data["alice_http"], data["bob"].user_id
                    )
                    ws = _connect_ws(ctx, data["alice"], args.ws_timeout)
                    case.truthy(ws.is_connected(), "WS 应连接成功")
                    wait_acks, _ = _ws_ack_collector(ws)
                    for index in range(burst):
                        _send_ws_message(ws, conv_id, f"t2 msg {index}")
                    acks = wait_acks(burst, timeout=args.ws_timeout + 5)
                    accepted = sum(
                        1
                        for item in acks
                        if item["status"] == ws_pb2.ACK_STATUS_ACCEPTED
                    )
                    rejected = sum(
                        1
                        for item in acks
                        if item["status"] == ws_pb2.ACK_STATUS_REJECTED
                    )
                    rate_limited = sum(1 for item in acks if item["code"] == 42900)
                    case.check(
                        accepted <= max_requests,
                        message="WS 通过数不应超过共享配额",
                        expected=f"<= {max_requests}",
                        actual=accepted,
                        evidence={
                            "acks": len(acks),
                            "accepted": accepted,
                            "rejected": rejected,
                            "rate_limited": rate_limited,
                        },
                    )
                    case.check(
                        rate_limited >= 20,
                        message="WS 应返回 42900 限流 ACK",
                        expected=">= 20",
                        actual=rate_limited,
                        evidence={"codes": rate_limited,
                                  "rejected": rejected},
                    )
                    ws.disconnect()

            # ── T3: OpenAPI 凭证写消息限流（独立桶）──────────────────
            if want("t3"):
                with ctx.case("T3 OpenAPI 写消息限流（独立凭证桶）") as case:
                    data = env["t3"]
                    mgmt = ctx.http(
                        base_url=config.openapi_url,
                        token=data["alice"],
                        name="rl-openapi-mgmt",
                    )
                    app = _ok(
                        case,
                        mgmt.post(
                            "/api/openapi/v2/apps",
                            json={"kind": "service", "name": f"rl-service-{suffix}"},
                        ),
                        "创建限流测试应用",
                    )
                    app_id = str(app["app"]["app_id"])
                    cred = _ok(
                        case,
                        mgmt.post(
                            f"/api/openapi/v2/apps/{app_id}/credentials",
                            json={"name": "rl", "scopes": ["message.send"]},
                        ),
                        "创建 OpenAPI 凭证",
                    )
                    credential = str(cred.get("plaintext_secret") or "")
                    case.truthy(credential.startswith("aim_oa_"), "OpenAPI 凭证明文应返回")
                    conv = _ok(
                        case,
                        mgmt.post(f"/api/openapi/v2/apps/{app_id}/direct-conversation"),
                        "创建 OpenAPI 单聊",
                    )
                    conv_id = str(conv["conversation"]["conversation_id"])
                    openapi_http = ctx.http(
                        base_url=config.openapi_url,
                        headers={"Authorization": f"OpenAPI {credential}"},
                        name="rl-openapi",
                    )
                    codes = {}
                    for _ in range(burst):
                        resp = openapi_http.post(
                            "/api/openapi/v2/messages",
                            json={
                                "conversation_id": conv_id,
                                "message_type": "text",
                                "content": "rl openapi test",
                                "client_msg_id": str(uuid.uuid4()),
                            },
                        )
                        code = resp.api_code
                        codes[code] = codes.get(code, 0) + 1
                    rate_limited = int(codes.get(42900, 0))
                    case.check(
                        rate_limited >= 20,
                        message="OpenAPI 独立凭证桶应在 100 次后触发限流",
                        expected=">= 20",
                        actual=rate_limited,
                        evidence={"code_distribution": codes},
                    )

            # ── T4: WS/REST 共享桶强证 ────────────────────────────────
            if want("t4"):
                with ctx.case("T4 WS/REST 共享桶（强证）") as case:
                    data = env["t4"]
                    conv_id = _make_conversation(
                        case, data["alice_http"], data["bob"].user_id
                    )
                    ws = _connect_ws(ctx, data["alice"], args.ws_timeout)
                    wait_acks, _ = _ws_ack_collector(ws)
                    for index in range(max_requests):
                        _send_ws_message(ws, conv_id, f"t4 phase1 {index}")
                    ws_acks = wait_acks(max_requests, timeout=args.ws_timeout + 5)
                    case.truthy(ws_acks, "Phase1 应收到 WS ACK")
                    case.truthy(ws.is_connected(), "限流不应踢断 WS 连接")

                    rest_codes: dict = {}
                    for _ in range(opcode_requests):
                        resp = data["alice_http"].get("/api/presence/friends")
                        code = resp.api_code
                        rest_codes[code] = rest_codes.get(code, 0) + 1
                    rl = int(rest_codes.get(42900, 0))
                    case.equal(
                        rl,
                        opcode_requests,
                        "WS 耗尽配额后 REST 应全部 429",
                        evidence={"rest_codes": rest_codes},
                    )
                    case.truthy(ws.is_connected(), "REST 限流后 WS 仍应保持连接")
                    ws.disconnect()

            # ── T5: 非 SEND_MESSAGE opcode 不受限 ─────────────────────
            if want("t5"):
                with ctx.case("T5 非 SEND_MESSAGE opcode 不受限") as case:
                    data = env["t5"]
                    conv_id = _make_conversation(
                        case, data["alice_http"], data["bob"].user_id
                    )
                    ws = _connect_ws(ctx, data["alice"], args.ws_timeout)
                    wait_acks, clear = _ws_ack_collector(ws)
                    for index in range(max_requests):
                        _send_ws_message(ws, conv_id, f"t5 phase1 {index}")
                    phase1 = wait_acks(max_requests, timeout=args.ws_timeout + 5)
                    phase1_rl = sum(1 for item in phase1 if item["code"] == 42900)
                    case.truthy(phase1_rl >= 1, "Phase1 应打满配额并出现限流")

                    clear()
                    for index in range(opcode_requests):
                        ws.send_typing(conv_id)
                    typing_acks = wait_acks(opcode_requests, timeout=0.5)
                    typing_rl = sum(1 for item in typing_acks if item["code"] == 42900)
                    case.equal(
                        typing_rl, 0, "TYPING 不应被限流", evidence={"acks": len(typing_acks)}
                    )

                    clear()
                    for _ in range(opcode_requests):
                        ws.send_heartbeat()
                    hb_acks = wait_acks(opcode_requests, timeout=5.0)
                    hb_rl = sum(1 for item in hb_acks if item["code"] == 42900)
                    case.equal(
                        hb_rl, 0, "HEARTBEAT 不应被限流", evidence={"acks": len(hb_acks)}
                    )

                    clear()
                    for index in range(opcode_requests):
                        ws.send_read_receipt(conv_id, last_read_message_id=index + 1)
                    rr_acks = wait_acks(opcode_requests, timeout=5.0)
                    rr_rl = sum(1 for item in rr_acks if item["code"] == 42900)
                    case.equal(
                        rr_rl,
                        0,
                        "READ_RECEIPT 不应被限流",
                        evidence={"acks": len(rr_acks)},
                    )

                    clear()
                    for index in range(opcode_requests):
                        ws.send_ack(index + 1)
                    ack_acks = wait_acks(opcode_requests, timeout=0.5)
                    ack_rl = sum(1 for item in ack_acks if item["code"] == 42900)
                    case.equal(
                        ack_rl, 0, "ACK 不应被限流", evidence={"acks": len(ack_acks)}
                    )
                    case.truthy(ws.is_connected(), "opcode 测试后 WS 应保持连接")
                    ws.disconnect()

    print(f"RL smoke status: {run.status}")
    return 0 if run.status == "passed" else 1


if __name__ == "__main__":
    raise SystemExit(main())
