#!/usr/bin/env python3
"""AIM LiveKit RTC 控制面端到端冒烟（基于 dev-tool/testsdk）。

覆盖：
- 用户自动注册/登录与会话成员权限（未认证、非成员）
- 发起/查询/加入/离开/结束通话与重复调用幂等
- 同会话并发发起只创建一个房间
- 同一用户多设备独立 participant、最小权限 Token claim 校验
- 真实 LiveKit Python SDK 多人加入、音频轨道发布/订阅、Webhook 状态同步
- 发起者离开不结束、结束后旧 Token 不能重建房间
- 伪造 LiveKit Webhook 签名被拒绝

用法::

    dev-tool/.venv/bin/python dev-tool/e2e/rtc_smoke.py
    dev-tool/.venv/bin/python dev-tool/e2e/rtc_smoke.py --gateway http://127.0.0.1:8888

每次运行产出 ``test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html}``。
"""

from __future__ import annotations

import argparse
import asyncio
import base64
import json
import os
import sys
import threading
import time
import uuid
from concurrent.futures import ThreadPoolExecutor

import requests

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from testsdk import (
    HttpClient,
    SDKConfig,
    TestContext,
    TestRun,
    login_account,
    register_and_login,
)

PASSWORD = "Password123"
ROLE_NAMES = ("alice", "bob", "charlie", "dave")


def _ok(case, response, label: str):
    case.status(response, 200, message=f"{label}: HTTP 200")
    case.api_ok(response, message=f"{label}: API 成功信封")
    return response.data


def _api_error(case, response, *, code: int, status: int, label: str):
    case.status(response, status, message=f"{label}: HTTP {status}")
    case.api_error(response, code=code, http_status=status, message=f"{label}: 业务码 {code}")


def _jwt_claims(token: str) -> dict:
    parts = token.split(".")
    if len(parts) != 3:
        raise ValueError("token is not a JWT")
    padding = "=" * (-len(parts[1]) % 4)
    return json.loads(base64.urlsafe_b64decode(parts[1] + padding))


def _assert_join_token(case, join_data: dict, *, room_name: str, label: str) -> dict:
    token = str(join_data.get("token") or "")
    case.truthy(token, f"{label}: 返回 token")
    case.equal(join_data.get("room_name"), room_name, f"{label}: room_name 一致")
    case.truthy(str(join_data.get("livekit_url") or "").startswith(("ws://", "wss://")), f"{label}: livekit_url 为 ws(s) URL")
    claims = _jwt_claims(token)
    video = claims.get("video") or {}
    now = time.time()
    exp = int(claims.get("exp") or 0)
    iat = int(claims.get("iat") or 0)
    case.check(exp > now, message=f"{label}: token 未过期", expected=f"> {now:.0f}", actual=exp)
    case.check(240 <= exp - iat <= 330, message=f"{label}: token TTL 约 5 分钟", expected="240..330s", actual=exp - iat)
    case.equal(video.get("roomJoin"), True, f"{label}: 只授予 RoomJoin")
    case.equal(video.get("room"), room_name, f"{label}: grant room 与响应一致")
    case.equal(video.get("canPublish"), True, f"{label}: 允许发布媒体")
    case.equal(video.get("canSubscribe"), True, f"{label}: 允许订阅媒体")
    case.equal(video.get("canPublishData"), False, f"{label}: 关闭 data 发布")
    case.equal(video.get("canUpdateOwnMetadata"), False, f"{label}: 关闭自改 metadata")
    for forbidden in ("roomCreate", "roomList", "roomAdmin", "roomRecord", "ingressAdmin"):
        case.check(not video.get(forbidden), message=f"{label}: 不得授予 {forbidden}", expected=False, actual=video.get(forbidden))
    identity = str(claims.get("identity") or "")
    case.truthy(identity, f"{label}: token 含服务端随机 identity")
    case.equal(claims.get("sub"), identity, f"{label}: sub 与 identity 一致")
    join_data["_identity"] = identity
    return video


def _wait_current(
    base_url: str,
    conversation_id: int,
    token: str,
    predicate,
    *,
    timeout: float,
) -> tuple[dict, list[dict]]:
    """Poll GET current from a worker thread while the LiveKit event loop runs."""
    deadline = time.monotonic() + timeout
    last = {"status": None, "joined": 0}
    session = requests.Session()
    try:
        while time.monotonic() < deadline:
            response = session.get(
                f"{base_url.rstrip('/')}/api/rtc/conversations/{conversation_id}/calls/current",
                headers={"Authorization": f"Bearer {token}"},
                timeout=5,
            )
            if response.status_code == 200:
                body = response.json()
                call = (body.get("body") or {}).get("call") or {}
                joined = [
                    p for p in call.get("participants") or []
                    if p.get("status") == "joined"
                ]
                last = {"status": call.get("status"), "joined": len(joined)}
                if predicate(call, joined):
                    return call, joined
            last = {"status": response.status_code, "joined": 0}
            time.sleep(0.25)
    finally:
        session.close()
    raise TimeoutError(f"RTC current call did not converge: {last}")


async def _livekit_scenario(
    *,
    livekit_url: str,
    gateway_url: str,
    conversation_id: int,
    creator_token: str,
    join_tokens: dict[str, str],
    timeout: float,
) -> dict:
    """Connect four participants, publish/subscribe audio, and verify webhook sync."""
    from livekit import rtc

    names = ("alice1", "alice2", "bob", "charlie")
    rooms = {name: rtc.Room() for name in names}
    subscribed: list[dict] = []

    def _on_subscribed(track, publication, participant, subscriber: str):
        kind = int(publication.kind)
        subscribed.append({
            "subscriber": subscriber,
            "publisher": participant.identity,
            "kind": kind,
            "sid": publication.sid,
        })

    for name in ("alice2", "bob", "charlie"):
        rooms[name].on(
            "track_subscribed",
            lambda track, pub, participant, _name=name: _on_subscribed(
                track, pub, participant, _name
            ),
        )

    loop = asyncio.get_running_loop()
    cleanup_errors: list[str] = []
    try:
        for name in names:
            await asyncio.wait_for(
                rooms[name].connect(
                    livekit_url,
                    join_tokens[name],
                    options=rtc.RoomOptions(
                        auto_subscribe=True,
                        connect_timeout=min(5.0, timeout),
                    ),
                ),
                timeout=timeout,
            )

        deadline = loop.time() + timeout
        while True:
            counts = {
                name: len(room.remote_participants) for name, room in rooms.items()
            }
            if all(count >= len(names) - 1 for count in counts.values()):
                break
            if loop.time() >= deadline:
                raise TimeoutError(f"remote participants did not converge: {counts}")
            await asyncio.sleep(0.1)

        identities = set()
        for name, room in rooms.items():
            identities.add(room.local_participant.identity)
            identities.update(room.remote_participants.keys())
        identity_count = len(identities)
        pair_distinct = (
            rooms["alice1"].local_participant.identity
            != rooms["alice2"].local_participant.identity
        )

        source = rtc.AudioSource(48000, 1)
        local_track = rtc.LocalAudioTrack.create_audio_track(
            "rtc-smoke-audio", source
        )
        publication = await rooms["alice1"].local_participant.publish_track(
            local_track,
            rtc.TrackPublishOptions(source=rtc.TrackSource.SOURCE_MICROPHONE),
        )
        frame = rtc.AudioFrame.create(48000, 1, 480)
        for _ in range(5):
            await source.capture_frame(frame)
            await asyncio.sleep(0.02)

        deadline = loop.time() + timeout
        while not subscribed and loop.time() < deadline:
            await asyncio.sleep(0.1)

        # Wait until signed LiveKit webhooks converge AIM to four joined participants.
        _call, joined = await asyncio.to_thread(
            _wait_current,
            gateway_url,
            conversation_id,
            creator_token,
            lambda call, joined: call.get("status") == "active" and len(joined) >= len(names),
            timeout=timeout,
        )
        joined_before = len(joined)

        # The call initiator leaving must not end the call; the other three remain.
        await rooms["alice1"].disconnect()
        call_after, joined_after = await asyncio.to_thread(
            _wait_current,
            gateway_url,
            conversation_id,
            creator_token,
            lambda call, joined: call.get("status") == "active"
            and len(joined) <= len(names) - 1,
            timeout=timeout,
        )
        left_ids = sorted(int(p.get("participant_id") or 0) for p in joined_after)
        return {
            "remote_counts": counts,
            "unique_identities": identity_count,
            "same_user_two_devices_distinct": pair_distinct,
            "published_track_sid": publication.sid,
            "subscribed_count": len(subscribed),
            "subscribed_audio_tracks": sum(
                1 for item in subscribed
                if item.get("kind") == int(rtc.TrackKind.KIND_AUDIO)
            ),
            "server_joined_before_creator_left": joined_before,
            "server_status_after_creator_left": call_after.get("status"),
            "server_joined_after_creator_left": len(joined_after),
            "remaining_participant_ids": left_ids,
        }
    finally:
        for room in rooms.values():
            try:
                await room.disconnect()
            except Exception as exc:  # noqa: BLE001 - best-effort cleanup
                cleanup_errors.append(type(exc).__name__)

async def _try_connect(livekit_url: str, token: str, timeout: float) -> str:
    from livekit import rtc

    room = rtc.Room()
    try:
        await asyncio.wait_for(
            room.connect(
                livekit_url,
                token,
                options=rtc.RoomOptions(connect_timeout=min(3.0, timeout)),
            ),
            timeout=timeout,
        )
        await room.disconnect()
        return "connected"
    except Exception as exc:  # noqa: BLE001 - the failure type is evidence only
        return type(exc).__name__


def _current_summary(http: HttpClient, conversation_id: int) -> tuple[bool, dict]:
    response = http.get(f"/api/rtc/conversations/{conversation_id}/calls/current")
    if response.status_code != 200:
        return False, {"http_status": response.status_code, "api_code": response.api_code}
    call = (response.data or {}).get("call") or {}
    joined = [
        p for p in call.get("participants") or []
        if p.get("status") == "joined"
    ]
    return (
        call.get("status") == "active" and len(joined) == 0,
        {
            "status": call.get("status"),
            "joined": len(joined),
        },
    )


def main() -> int:
    parser = argparse.ArgumentParser(description="AIM LiveKit RTC 控制面端到端冒烟")
    parser.add_argument("--gateway", default="", help="gateway HTTP 地址")
    parser.add_argument("--artifacts-root", default="", help="产物根目录")
    parser.add_argument("--wait-users", type=float, default=4.0, help="等待用户事件同步秒数")
    parser.add_argument("--livekit-timeout", type=float, default=12.0, help="LiveKit 连接/同步超时秒数")
    parser.add_argument("--no-logout", action="store_true", help="不执行最终登出清理")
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
    config.timeout = max(config.timeout, args.livekit_timeout)
    gateway_url = config.base_url

    suffix = uuid.uuid4().hex[:8]
    env: dict = {}

    with TestRun(name="aim-rtc-smoke", config=config) as run:  # noqa: SIM117
        with TestContext(run, config) as ctx:
            auth_http = ctx.http(name="auth")

            # ── 1. Setup: fresh users and a group conversation ────────
            with ctx.case("setup: 注册测试用户并创建群聊") as case:
                for role in ROLE_NAMES:
                    email = f"rtc_{role}_{suffix}@aim.dev"
                    username = f"rtc_{role}_{suffix}"
                    account = register_and_login(
                        auth_http,
                        email,
                        PASSWORD,
                        username,
                        device_id=str(uuid.uuid4()),
                    )
                    env[role] = account
                    env[f"{role}_http"] = ctx.http(token=account, name=role)
                    case.truthy(account.user_id > 0, f"{role}: 登录返回 user_id")

                if args.wait_users > 0:
                    time.sleep(args.wait_users)

                alice_http: HttpClient = env["alice_http"]
                group = alice_http.post(
                    "/api/conversations/group",
                    json={
                        "member_ids": [env["bob"].user_id, env["charlie"].user_id],
                        "name": f"rtc-smoke-{suffix}",
                    },
                )
                group_data = _ok(case, group, "创建 RTC 测试群聊")
                conversation_id = int(group_data["conversation_id"])
                env["conversation_id"] = conversation_id
                ctx.state.update({"conversation_id": conversation_id})

                alice = env["alice"]
                alice2 = login_account(
                    auth_http,
                    alice.email,
                    PASSWORD,
                    device_id=str(uuid.uuid4()),
                    username=alice.username,
                )
                case.equal(alice2.user_id, alice.user_id, "第二设备登录同一用户")
                case.not_equal(alice2.device_id, alice.device_id, "第二设备 device_id 不同")
                env["alice2"] = alice2
                env["alice2_http"] = ctx.http(token=alice2, name="alice-device2")

            # ── 2. Auth + non-member authorization ────────────────────
            with ctx.case("权限: 未认证与非会话成员被拒绝") as case:
                conversation_id = env["conversation_id"]
                outsider_http: HttpClient = env["dave_http"]
                anon_http = ctx.http(name="anonymous")

                unauth = anon_http.get(
                    f"/api/rtc/conversations/{conversation_id}/calls/current"
                )
                case.status(unauth, 401, message="未认证查询当前通话应 401")
                case.api_error(unauth, http_status=401, message="未认证应返回业务错误")

                non_member_start = outsider_http.post(
                    f"/api/rtc/conversations/{conversation_id}/calls"
                )
                _api_error(
                    case,
                    non_member_start,
                    code=40331,
                    status=403,
                    label="非成员发起通话",
                )

            # ── 3. Start / conflict / current query ───────────────────
            with ctx.case("发起通话: 成功、重复冲突、当前查询") as case:
                conversation_id = env["conversation_id"]
                alice_http: HttpClient = env["alice_http"]
                bob_http: HttpClient = env["bob_http"]
                outsider_http: HttpClient = env["dave_http"]

                start_resp = alice_http.post(
                    f"/api/rtc/conversations/{conversation_id}/calls"
                )
                start_data = _ok(case, start_resp, "alice 发起通话")
                call = start_data.get("call") or {}
                call_id = int(call.get("call_id") or 0)
                room_name = str(call.get("room_name") or "")
                env["call_id"] = call_id
                env["room_name"] = room_name
                ctx.state.update({"call_id": call_id, "room_name": room_name})
                case.truthy(call_id > 0, "返回 call_id")
                case.equal(call.get("conversation_id"), conversation_id, "call.conversation_id 一致")
                case.equal(call.get("created_by"), env["alice"].user_id, "created_by 为发起者")
                case.equal(call.get("status"), "active", "发起后状态 active")
                case.check(
                    room_name.startswith("aim-call-"),
                    message="room_name 由服务端生成",
                    expected="aim-call-*",
                    actual=room_name,
                )
                case.equal(call.get("max_participants"), 50, "max_participants 默认 50")

                dup_start = bob_http.post(
                    f"/api/rtc/conversations/{conversation_id}/calls"
                )
                _api_error(
                    case,
                    dup_start,
                    code=40930,
                    status=409,
                    label="重复发起同会话通话",
                )

                current_resp = bob_http.get(
                    f"/api/rtc/conversations/{conversation_id}/calls/current"
                )
                current_data = _ok(case, current_resp, "bob 查询当前通话")
                current = current_data.get("call") or {}
                case.equal(current.get("call_id"), call_id, "当前通话 ID 一致")
                case.equal(current.get("participants"), [], "未连接时在线参与者为空")

                outsider_current = outsider_http.get(
                    f"/api/rtc/conversations/{conversation_id}/calls/current"
                )
                _api_error(
                    case,
                    outsider_current,
                    code=40331,
                    status=403,
                    label="非成员查询当前通话",
                )

            # ── 4. Join: membership, multi-device, token grants ───────
            with ctx.case("加入: 多设备独立 participant 与最小权限 Token") as case:
                call_id = env["call_id"]
                room_name = env["room_name"]
                conversation_id = env["conversation_id"]

                outsider_join = env["dave_http"].post(f"/api/rtc/calls/{call_id}/join")
                _api_error(
                    case,
                    outsider_join,
                    code=40331,
                    status=403,
                    label="非成员加入通话",
                )

                joins: dict[str, dict] = {}
                for key, client_name in (
                    ("alice1", "alice_http"),
                    ("alice2", "alice2_http"),
                    ("bob", "bob_http"),
                    ("charlie", "charlie_http"),
                ):
                    response = env[client_name].post(f"/api/rtc/calls/{call_id}/join")
                    data = _ok(case, response, f"{key} 申请加入")
                    token = str(data.get("token") or "")
                    ctx.redactor.add_secret(token)
                    _assert_join_token(case, data, room_name=room_name, label=key)
                    joins[key] = data
                    ctx.state.set(f"participant_{key}", int(data["participant_id"]))

                case.equal(
                    len({int(item["participant_id"]) for item in joins.values()}),
                    4,
                    "每次 join 生成独立 participant_id",
                )
                case.equal(
                    len({item["_identity"] for item in joins.values()}),
                    4,
                    "每次 join 生成独立 LiveKit identity",
                )
                case.not_equal(
                    joins["alice1"]["_identity"],
                    joins["alice2"]["_identity"],
                    "同一用户两设备 identity 不共享",
                )
                env["joins"] = joins

                current_resp = env["alice_http"].get(
                    f"/api/rtc/conversations/{conversation_id}/calls/current"
                )
                current = _ok(case, current_resp, "join 后查询当前通话")["call"]
                case.equal(
                    current.get("participants"),
                    [],
                    "LiveKit 尚未连接时 participant 保持 joining，不计入在线",
                )

                bad_auth = ctx.http(token="invalid-token", name="bad-auth").post(
                    f"/api/rtc/calls/{call_id}/join"
                )
                case.status(bad_auth, 401, message="伪造 AIM Token 加入应 401")

            # ── 5. Leave ownership + idempotency ──────────────────────
            with ctx.case("离开: participant 归属、404 与幂等") as case:
                call_id = env["call_id"]
                conversation_id = env["conversation_id"]
                joins = env["joins"]
                p_alice1 = int(joins["alice1"]["participant_id"])

                bob_leave_other = env["bob_http"].post(
                    f"/api/rtc/calls/{call_id}/leave",
                    json={"participant_id": p_alice1},
                )
                _api_error(
                    case,
                    bob_leave_other,
                    code=40332,
                    status=403,
                    label="bob 尝试踢出 alice 的 participant",
                )

                missing_leave = env["alice_http"].post(
                    f"/api/rtc/calls/{call_id}/leave",
                    json={"participant_id": 999999999},
                )
                _api_error(
                    case,
                    missing_leave,
                    code=40431,
                    status=404,
                    label="离开不存在的 participant",
                )

                # A throwaway connection proves repeated leave is idempotent.
                temp_join = env["alice2_http"].post(f"/api/rtc/calls/{call_id}/join")
                temp_data = _ok(case, temp_join, "alice 第二设备额外申请一次 join")
                ctx.redactor.add_secret(temp_data.get("token"))
                temp_pid = int(temp_data["participant_id"])
                leave_once = env["alice2_http"].post(
                    f"/api/rtc/calls/{call_id}/leave",
                    json={"participant_id": temp_pid},
                )
                leave_once_data = _ok(case, leave_once, "第一次 leave")
                leave_twice = env["alice_http"].post(
                    f"/api/rtc/calls/{call_id}/leave",
                    json={"participant_id": temp_pid},
                )
                leave_twice_data = _ok(case, leave_twice, "第二次 leave（幂等）")
                case.equal(
                    leave_twice_data.get("left_at"),
                    leave_once_data.get("left_at"),
                    "重复 leave 返回同一 left_at",
                )

                current_resp = env["alice_http"].get(
                    f"/api/rtc/conversations/{conversation_id}/calls/current"
                )
                current = _ok(case, current_resp, "离开后查询当前通话")["call"]
                case.equal(current.get("status"), "active", "离开 participant 不结束通话")

            # ── 6. Real LiveKit multi-party audio + webhook sync ──────
            with ctx.case("真实 LiveKit: 4 端加入、音频发布订阅与 Webhook 同步") as case:
                call_id = env["call_id"]
                conversation_id = env["conversation_id"]
                joins = env["joins"]
                livekit_url = str(joins["alice1"]["livekit_url"])
                join_tokens = {
                    "alice1": joins["alice1"]["token"],
                    "alice2": joins["alice2"]["token"],
                    "bob": joins["bob"]["token"],
                    "charlie": joins["charlie"]["token"],
                }
                with ctx.trace_step(
                    "LiveKit 多端实时连接与音频轨道发布订阅",
                    method="RTC",
                    url=livekit_url,
                    request_summary={"conversation_id": conversation_id, "participants": 4},
                ) as step:
                    result = asyncio.run(
                        _livekit_scenario(
                            livekit_url=livekit_url,
                            gateway_url=gateway_url,
                            conversation_id=conversation_id,
                            creator_token=env["alice"].access_token,
                            join_tokens=join_tokens,
                            timeout=args.livekit_timeout,
                        )
                    )
                    step["status"] = 200
                    step["response_summary"] = result
                    step["ok"] = True

                case.equal(result["unique_identities"], 4, "四个独立 LiveKit 参与者身份")
                case.equal(
                    result["remote_counts"],
                    {"alice1": 3, "alice2": 3, "bob": 3, "charlie": 3},
                    "每个客户端看到其余 3 个远端参与者",
                )
                case.truthy(
                    result["same_user_two_devices_distinct"],
                    "同一用户两设备对应不同 LiveKit identity",
                )
                case.truthy(
                    result["subscribed_audio_tracks"] >= 1,
                    "至少一个远端客户端订阅到音频轨道",
                    evidence={
                        "subscribed_count": result["subscribed_count"],
                        "audio_tracks": result["subscribed_audio_tracks"],
                    },
                )
                case.equal(
                    result["server_joined_before_creator_left"],
                    4,
                    "Webhook 同步后 GET current 显示 4 个 joined 参与者",
                )
                case.equal(
                    result["server_status_after_creator_left"],
                    "active",
                    "发起者离开后通话保持 active",
                )
                case.equal(
                    result["server_joined_after_creator_left"],
                    3,
                    "发起者离开后剩余 3 个在线参与者",
                )

                poll_http = ctx.http(token=env["alice"], name="rtc-poll", capture=False)
                case.eventually(
                    lambda: _current_summary(poll_http, conversation_id),
                    timeout=args.livekit_timeout,
                    interval=0.3,
                    description="全部客户端断开后 GET current 收敛到 0 在线且通话仍 active",
                )

            # ── 7. End call, idempotency, old token invalidation ──────
            with ctx.case("结束: 幂等、旧 Token 失效、可发起新通话") as case:
                call_id = env["call_id"]
                conversation_id = env["conversation_id"]
                old_livekit_url = str(env["joins"]["bob"]["livekit_url"])
                old_bob_token = str(env["joins"]["bob"]["token"])

                end_resp = env["alice_http"].delete(f"/api/rtc/calls/{call_id}")
                end_data = _ok(case, end_resp, "发起者结束通话")
                case.equal(end_data.get("call_id"), call_id, "结束返回 call_id")
                case.equal(end_data.get("status"), "ended", "结束状态 ended")
                case.equal(end_data.get("ended_reason"), "creator_ended", "结束原因 creator_ended")
                case.truthy(int(end_data.get("ended_at") or 0) > 0, "返回 ended_at")

                end_twice = env["alice_http"].delete(f"/api/rtc/calls/{call_id}")
                end_twice_data = _ok(case, end_twice, "重复结束幂等")
                case.equal(end_twice_data.get("ended_at"), end_data.get("ended_at"), "重复结束 ended_at 不变")
                case.equal(end_twice_data.get("ended_reason"), "creator_ended", "重复结束原因不变")

                ended_current = env["alice_http"].get(
                    f"/api/rtc/conversations/{conversation_id}/calls/current"
                )
                _api_error(
                    case,
                    ended_current,
                    code=40430,
                    status=404,
                    label="结束后查询当前通话",
                )

                with ctx.trace_step(
                    "结束后的旧 LiveKit Token 重连尝试",
                    method="RTC",
                    url=old_livekit_url,
                    request_summary={"call_id": call_id},
                ) as step:
                    connect_result = asyncio.run(
                        _try_connect(old_livekit_url, old_bob_token, 5.0)
                    )
                    step["status"] = 200
                    step["response_summary"] = {"connect_result": connect_result}
                    step["ok"] = connect_result != "connected"
                case.not_equal(
                    connect_result,
                    "connected",
                    "已结束房间不能被旧 Token 重建（room.auto_create=false）",
                )

                # Same conversation can immediately start a fresh call; bob is a member.
                new_start = env["bob_http"].post(
                    f"/api/rtc/conversations/{conversation_id}/calls"
                )
                new_data = _ok(case, new_start, "结束后由 bob 发起新通话")
                new_call = new_data.get("call") or {}
                new_call_id = int(new_call.get("call_id") or 0)
                case.not_equal(new_call_id, call_id, "新通话获得新 call_id")
                case.equal(new_call.get("created_by"), env["bob"].user_id, "新通话发起者为 bob")
                new_end = env["bob_http"].delete(f"/api/rtc/calls/{new_call_id}")
                _ok(case, new_end, "清理结束新通话")

            # ── 8. Concurrent start creates exactly one room ──────────
            with ctx.case("并发: 同会话同时发起只创建一个活跃通话") as case:
                race_group_resp = env["alice_http"].post(
                    "/api/conversations/group",
                    json={
                        "member_ids": [env["bob"].user_id, env["charlie"].user_id],
                        "name": f"rtc-race-{suffix}",
                    },
                )
                race_conv = int(_ok(case, race_group_resp, "创建并发测试群聊")["conversation_id"])
                race_roles = ("alice", "bob", "charlie")
                race_clients = {
                    role: ctx.http(token=env[role], name=f"race-{role}")
                    for role in race_roles
                }
                barrier = threading.Barrier(len(race_roles))

                def _race_start(role: str):
                    barrier.wait(timeout=10)
                    return role, race_clients[role].post(
                        f"/api/rtc/conversations/{race_conv}/calls"
                    )

                with ThreadPoolExecutor(max_workers=len(race_roles)) as pool:
                    results = list(pool.map(_race_start, race_roles))

                summary = [
                    {"role": role, "status": resp.status_code, "code": resp.api_code}
                    for role, resp in results
                ]
                successes = [(role, resp) for role, resp in results if resp.is_api_ok()]
                conflicts = [
                    (role, resp) for role, resp in results
                    if resp.status_code == 409 and resp.api_code == 40930
                ]
                with ctx.trace_step(
                    "并发发起结果汇总",
                    method="RTC",
                    url=f"/api/rtc/conversations/{race_conv}/calls",
                    response_summary={"results": summary},
                ) as step:
                    step["status"] = 200
                    step["ok"] = len(successes) == 1 and len(conflicts) == len(race_roles) - 1
                case.equal(len(successes), 1, "并发发起恰好一个成功")
                case.equal(len(conflicts), len(race_roles) - 1, "其余并发请求返回 409/40930")

                if successes:
                    winner_role, winner_resp = successes[0]
                    winner_call = (winner_resp.data or {}).get("call") or {}
                    winner_call_id = int(winner_call.get("call_id") or 0)
                    case.equal(
                        winner_call.get("created_by"),
                        env[winner_role].user_id,
                        "成功通话的 created_by 与胜出用户一致",
                    )
                    current_resp = race_clients[winner_role].get(
                        f"/api/rtc/conversations/{race_conv}/calls/current"
                    )
                    current = (_ok(case, current_resp, "查询并发通话当前状态") or {}).get("call") or {}
                    case.equal(current.get("call_id"), winner_call_id, "当前通话即唯一成功房间")
                    race_clients[winner_role].delete(f"/api/rtc/calls/{winner_call_id}")

            # ── 9. Forged LiveKit webhook signature rejected ──────────
            with ctx.case("Webhook: 伪造签名被拒绝") as case:
                webhook_http = ctx.http(name="webhook")
                forged = webhook_http.post(
                    "/api/rtc/webhooks/livekit",
                    data=b'{"event":"room_started","id":"forged"}',
                    headers={
                        "Content-Type": "application/webhook+json",
                        "Authorization": "forged.jwt.value",
                    },
                )
                _api_error(
                    case,
                    forged,
                    code=40130,
                    status=401,
                    label="伪造 LiveKit Webhook 签名",
                )

            # ── 10. Optional logout cleanup ───────────────────────────
            if not args.no_logout:
                with ctx.case("cleanup: 登出测试用户") as case:
                    for role in ROLE_NAMES:
                        response = env[f"{role}_http"].post("/api/auth/logout")
                        _ok(case, response, f"logout {role}")
                    response = env["alice2_http"].post("/api/auth/logout")
                    _ok(case, response, "logout alice device2")

    print(f"RTC smoke status: {run.status}")
    return 0 if run.status == "passed" else 1


if __name__ == "__main__":
    raise SystemExit(main())
