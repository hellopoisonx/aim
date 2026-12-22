#!/usr/bin/env python3
"""AIM 端到端接口测试套件（基于 dev-tool/testsdk）。

覆盖 gateway 全部 REST 端点与 WebSocket 帧协议，统一产出
``test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html}``。

用法::

    dev-tool/.venv/bin/python dev-tool/e2e/e2e_suite.py
    dev-tool/.venv/bin/python dev-tool/e2e/e2e_suite.py --gateway http://127.0.0.1:8888
"""

from __future__ import annotations

import argparse
import hashlib
import os
import sys
import time
import uuid

import requests

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from pb import ws_pb2  # noqa: E402
from testsdk import (  # noqa: E402
    Account,
    SDKConfig,
    TestContext,
    TestRun,
)

PASSWORD = "Password123"
BOT_ACTIONS = [
    "bot.self.read",
    "bot.conversation.list",
    "bot.message.send",
    "bot.webhook.read",
    "bot.webhook.write",
    "bot.webhook.delete",
    "bot.webhook.subscribe.message_created",
    "bot.conversation.history",
    "bot.conversation.members.read",
    "bot.read_receipt.write",
    "bot.read_receipt.read",
    "bot.attachment.download",
]


def _unique(prefix: str) -> str:
    return f"{prefix}_{uuid.uuid4().hex[:8]}"


def _ok(case, response, label: str):
    case.status(response, 200, message=f"{label}: HTTP 状态应为 200")
    case.api_ok(response, message=f"{label}: API 应返回成功信封")
    return response.data


def _account_from_login(email: str, username: str, password: str, data: dict) -> Account:
    return Account(
        email=email,
        password=password,
        username=username,
        access_token=str(data["access_token"]),
        refresh_token=str(data["refresh_token"]),
        expires_at=int(data["expires_at"]),
        user_id=int(data["user_id"]),
        device_id="",
    )


def _upload_and_complete(case, ctx, http, conversation_id: int, content: bytes, name: str):
    sha256 = hashlib.sha256(content).hexdigest()
    init_resp = http.post(
        "/api/attachments/init",
        json={
            "conversation_id": conversation_id,
            "kind": "file",
            "original_name": name,
            "mime": "text/plain",
            "size": len(content),
            "sha256": sha256,
        },
    )
    init = _ok(case, init_resp, "init 附件上传")
    file_id = init["file_id"]
    case.truthy(file_id, "init 返回 file_id")
    case.truthy(init.get("upload_url"), "init 返回预签名 upload_url")

    with ctx.trace_step(
        "PUT presigned upload url",
        method="PUT",
        url="presigned://s3/upload",
        request_summary={"file_id": file_id, "size": len(content)},
    ) as step:
        put_resp = requests.put(
            init["upload_url"],
            data=content,
            headers=init.get("headers") or {},
            timeout=10,
        )
        step["status"] = put_resp.status_code
        step["response_summary"] = {"status": put_resp.status_code}
        step["ok"] = put_resp.status_code == 200
    case.equal(put_resp.status_code, 200, "预签名 URL 上传应返回 200")

    complete_resp = http.post(
        f"/api/attachments/{file_id}/complete", json={"sha256": sha256}
    )
    complete = _ok(case, complete_resp, "complete 附件上传")
    case.equal(complete.get("status"), "uploaded", "附件完成后状态应为 uploaded")
    return file_id, complete


def main() -> int:
    parser = argparse.ArgumentParser(description="AIM 端到端接口测试套件（testsdk）")
    parser.add_argument("--gateway", default="", help="gateway HTTP 地址")
    parser.add_argument("--artifacts-root", default="", help="产物根目录")
    parser.add_argument("--wait-users", type=float, default=4.0, help="等待用户事件同步秒数")
    parser.add_argument("--ws-timeout", type=float, default=10.0, help="WS 帧等待超时秒数")
    parser.add_argument("--no-logout", action="store_true", help="不执行最终登出清理")
    args = parser.parse_args()

    config = SDKConfig.from_env()
    if args.gateway:
        config.base_url = args.gateway.rstrip("/")
        config.ws_url = args.gateway.replace("http://", "ws://").replace(
            "https://", "wss://"
        ).rstrip("/") + "/ws"
    if args.artifacts_root:
        config.artifacts_root = args.artifacts_root
    config.timeout = max(config.timeout, args.ws_timeout)

    suffix = uuid.uuid4().hex[:8]
    env: dict = {"accounts": {}, "ids": {}, "clients": {}, "ws": {}, "misc": {}}

    with TestRun(name="aim-e2e", config=config) as run:
        with TestContext(run, config) as ctx:
            auth_http = ctx.http(name="auth")

            # ── 1. Auth ────────────────────────────────────────────────
            with ctx.case("auth: 注册/登录/刷新/登出与错误分支") as case:
                for role in ("alice", "bob", "charlie", "dave"):
                    email = f"e2e_{role}_{suffix}@aim.dev"
                    username = f"e2e_{role}_{suffix}"
                    device_id = str(uuid.uuid4())
                    reg = auth_http.post(
                        "/api/auth/register",
                        json={
                            "email": email,
                            "password": PASSWORD,
                            "username": username,
                            "device_id": device_id,
                        },
                    )
                    reg_data = _ok(case, reg, f"register {role}")
                    user_id = int(reg_data["user_id"])
                    login = auth_http.post(
                        "/api/auth/login",
                        json={"email": email, "password": PASSWORD, "device_id": device_id},
                    )
                    login_data = _ok(case, login, f"login {role}")
                    account = _account_from_login(email, username, PASSWORD, login_data)
                    account.device_id = device_id
                    env["accounts"][role] = account
                    env["ids"][role] = user_id
                    env["clients"][role] = ctx.http(token=account, name=role)
                    case.equal(account.user_id, user_id, f"{role} login user_id 一致")

                ctx.state.update(
                    {f"{role}_id": uid for role, uid in env["ids"].items()}
                )

                # 重复注册
                dup = auth_http.post(
                    "/api/auth/register",
                    json={
                        "email": env["accounts"]["alice"].email,
                        "password": PASSWORD,
                        "username": "dup",
                        "device_id": str(uuid.uuid4()),
                    },
                )
                case.api_error(dup, code=40900, message="重复注册应返回 user exists")
                case.status(dup, {409, 400}, message="重复注册 HTTP 状态")

                # 错误密码
                wrong = auth_http.post(
                    "/api/auth/login",
                    json={
                        "email": env["accounts"]["alice"].email,
                        "password": "WrongPassword123",
                        "device_id": str(uuid.uuid4()),
                    },
                )
                case.api_error(wrong, code=40100, message="错误密码应返回 invalid credentials")

                # 无效 token
                bad_http = ctx.http(token="invalid-token", name="invalid-auth")
                bad = bad_http.get(f"/api/users/by-id/{env['ids']['alice']}")
                case.api_error(bad, code=1004, message="无效 token 应返回 invalid token")
                case.check(
                    bad.status_code is not None and bad.status_code >= 400,
                    message="无效 token 应返回 4xx",
                    expected=">= 400",
                    actual=bad.status_code,
                )

                # refresh + logout 使用临时用户
                temp_email = f"e2e_temp_{suffix}@aim.dev"
                temp_device = str(uuid.uuid4())
                temp_reg = auth_http.post(
                    "/api/auth/register",
                    json={
                        "email": temp_email,
                        "password": PASSWORD,
                        "username": f"e2e_temp_{suffix}",
                        "device_id": temp_device,
                    },
                )
                _ok(case, temp_reg, "register temp")
                temp_login = auth_http.post(
                    "/api/auth/login",
                    json={"email": temp_email, "password": PASSWORD, "device_id": temp_device},
                )
                temp_data = _ok(case, temp_login, "login temp")
                refresh = auth_http.post(
                    "/api/auth/refresh",
                    json={"refresh_token": temp_data["refresh_token"]},
                )
                refresh_data = _ok(case, refresh, "refresh temp")
                case.truthy(
                    refresh_data.get("access_token"), "refresh 应返回 access_token"
                )
                case.truthy(
                    refresh_data.get("refresh_token"), "refresh 应返回 refresh_token"
                )
                case.truthy(int(refresh_data.get("expires_at") or 0), "refresh 应返回 expires_at")
                temp_http = ctx.http(token=refresh_data["access_token"], name="temp")
                logout = temp_http.post("/api/auth/logout")
                logout_data = _ok(case, logout, "logout temp")
                case.equal(logout_data.get("success"), True, "logout 应返回 success=true")

            # ── 2. Users & Friends ─────────────────────────────────────
            with ctx.case("users/friends: 搜索/资料/申请/接受/拒绝/在线状态") as case:
                if args.wait_users > 0:
                    time.sleep(args.wait_users)
                alice_http = env["clients"]["alice"]
                bob_http = env["clients"]["bob"]
                charlie_http = env["clients"]["charlie"]
                dave_http = env["clients"]["dave"]
                alice_id = env["ids"]["alice"]
                bob_id = env["ids"]["bob"]
                charlie_id = env["ids"]["charlie"]
                dave_id = env["ids"]["dave"]

                search = alice_http.get(
                    f"/api/users/by-name/{env['accounts']['alice'].username}"
                )
                search_data = _ok(case, search, "按用户名搜索")
                users = search_data.get("users") or []
                case.contains(
                    [int(item.get("id", 0)) for item in users],
                    alice_id,
                    "搜索结果应包含 alice",
                )

                user_resp = alice_http.get(f"/api/users/by-id/{bob_id}")
                user_data = _ok(case, user_resp, "按 ID 获取用户")
                case.equal(
                    int(user_data.get("user", {}).get("id", 0)), bob_id, "用户 ID 一致"
                )
                case.not_equal(user_resp.trace_id, None, "HTTP 响应应带 trace_id")

                add = alice_http.post(f"/api/users/friends/{bob_id}")
                add_data = _ok(case, add, "Alice 添加 Bob 好友")
                case.equal(
                    add_data.get("friendship", {}).get("status"),
                    "pending",
                    "好友申请状态应为 pending",
                )

                apps = bob_http.get("/api/friends/applications")
                apps_data = _ok(case, apps, "Bob 查看好友申请")
                app_entries = apps_data.get("applications") or []
                case.contains(
                    [
                        int(item.get(field, 0))
                        for item in app_entries
                        for field in ("user_id", "friend_id")
                    ],
                    alice_id,
                    "Bob 申请列表应包含 Alice",
                )

                accept = bob_http.post(f"/api/friends/accept/{alice_id}")
                accept_data = _ok(case, accept, "Bob 接受好友")
                case.equal(
                    accept_data.get("friendship", {}).get("status"),
                    "accepted",
                    "接受后状态应为 accepted",
                )

                alice_friends = _ok(
                    case, alice_http.get("/api/friends/me"), "Alice 好友列表"
                )
                case.contains(
                    [int(item.get("friend_id", 0)) for item in alice_friends.get("friends") or []],
                    bob_id,
                    "Alice 好友列表应包含 Bob",
                )
                bob_friends = _ok(
                    case, bob_http.get("/api/friends/me"), "Bob 好友列表"
                )
                case.contains(
                    [int(item.get("friend_id", 0)) for item in bob_friends.get("friends") or []],
                    alice_id,
                    "Bob 好友列表应包含 Alice",
                )

                # 在线状态：Bob 建连后 Alice 应看到 online
                bob_ws = ctx.ws(token=env["accounts"]["bob"], timeout=args.ws_timeout)
                bob_ws.connect()
                case.truthy(bob_ws.is_connected(), "Bob WS 应连接成功")

                def bob_online():
                    resp = alice_http.get("/api/presence/friends")
                    if not resp.is_api_ok():
                        return False, {"status": resp.status_code, "body": resp.body}
                    presences = (resp.data or {}).get("presences") or []
                    entry = next(
                        (
                            item
                            for item in presences
                            if int(item.get("user_id", 0)) == bob_id
                        ),
                        None,
                    )
                    if entry and entry.get("status") == "online":
                        return True, entry
                    return False, {"presences": presences}

                case.eventually(
                    bob_online,
                    timeout=6.0,
                    interval=0.4,
                    description="Bob presence online",
                )
                env["ws"]["bob"] = bob_ws

                # 拒绝好友申请（Dave → Charlie，Charlie 拒绝）
                dave_add = dave_http.post(f"/api/users/friends/{charlie_id}")
                _ok(case, dave_add, "Dave 添加 Charlie")
                reject = charlie_http.post(f"/api/friends/reject/{dave_id}")
                reject_data = _ok(case, reject, "Charlie 拒绝好友")
                case.not_equal(
                    reject_data.get("friendship", {}).get("status"),
                    "pending",
                    "拒绝后不应保持 pending",
                )
                charlie_apps = _ok(
                    case, charlie_http.get("/api/friends/applications"), "Charlie 申请列表"
                )
                case.not_contains(
                    [
                        int(item.get(field, 0))
                        for item in charlie_apps.get("applications") or []
                        for field in ("user_id", "friend_id")
                    ],
                    dave_id,
                    "拒绝后申请列表不应再包含 Dave",
                )

            # ── 3. Friend tags ─────────────────────────────────────────
            with ctx.case("friend-tags: 标签创建/改名/绑定/解绑/删除") as case:
                alice_http = env["clients"]["alice"]
                bob_id = env["ids"]["bob"]
                tag_name = _unique("tag")
                tag = _ok(
                    case,
                    alice_http.post("/api/friends/tags", json={"name": tag_name}),
                    "创建好友标签",
                )
                tag_id = int(tag["tag"]["id"])
                case.equal(tag["tag"]["name"], tag_name, "标签名称一致")

                tags = _ok(
                    case, alice_http.get("/api/friends/tags"), "标签列表"
                )
                case.contains(
                    [int(item.get("id", 0)) for item in tags.get("tags") or []],
                    tag_id,
                    "标签列表应包含新标签",
                )

                renamed = _unique("tagr")
                rename = _ok(
                    case,
                    alice_http.put(f"/api/friends/tags/{tag_id}", json={"name": renamed}),
                    "重命名标签",
                )
                case.equal(rename["tag"]["name"], renamed, "标签改名生效")

                set_resp = _ok(
                    case,
                    alice_http.put(
                        f"/api/friends/{bob_id}/tags", json={"tag_ids": [tag_id]}
                    ),
                    "为好友设置标签",
                )
                case.contains(
                    [int(item.get("id", 0)) for item in set_resp["friendship"].get("tags") or []],
                    tag_id,
                    "好友标签应包含设置的标签",
                )

                removed = _ok(
                    case,
                    alice_http.delete(f"/api/friends/{bob_id}/tags/{tag_id}"),
                    "移除好友标签",
                )
                case.not_contains(
                    [int(item.get("id", 0)) for item in removed["friendship"].get("tags") or []],
                    tag_id,
                    "移除后好友不应再带该标签",
                )

                deleted = _ok(
                    case,
                    alice_http.delete(f"/api/friends/tags/{tag_id}"),
                    "删除标签",
                )
                case.equal(deleted.get("deleted"), True, "删除标签应返回 deleted=true")

            # ── 4. Conversations / group management ────────────────────
            with ctx.case("conversations: 单聊/群聊/成员/管理员/转让/退出/解散") as case:
                alice_http = env["clients"]["alice"]
                bob_http = env["clients"]["bob"]
                charlie_http = env["clients"]["charlie"]
                alice_id = env["ids"]["alice"]
                bob_id = env["ids"]["bob"]
                charlie_id = env["ids"]["charlie"]
                dave_id = env["ids"]["dave"]

                direct = _ok(
                    case,
                    alice_http.post(
                        "/api/conversations",
                        json={"conversation_type": "direct", "member_ids": [bob_id]},
                    ),
                    "创建单聊",
                )
                direct_id = int(direct["conversation_id"])
                case.equal(direct.get("conversation_type"), "direct", "单聊类型正确")
                env["misc"]["direct_conversation_id"] = direct_id

                group = _ok(
                    case,
                    alice_http.post(
                        "/api/conversations/group",
                        json={
                            "member_ids": [bob_id, charlie_id],
                            "name": _unique("group"),
                        },
                    ),
                    "创建群聊",
                )
                group_id = int(group["conversation_id"])
                case.equal(group.get("conversation_type"), "group", "群聊类型正确")
                env["misc"]["group_id"] = group_id

                convs = _ok(case, alice_http.get("/api/conversations"), "会话列表")
                conv_ids = [
                    int(item.get("conversation_id", 0))
                    for item in convs.get("conversations") or []
                ]
                case.contains(conv_ids, direct_id, "会话列表应包含单聊")
                case.contains(conv_ids, group_id, "会话列表应包含群聊")

                members = _ok(
                    case,
                    alice_http.get(f"/api/conversations/{group_id}/members"),
                    "群成员详情",
                )
                member_ids = [
                    int(item.get("user_id", 0)) for item in members.get("members") or []
                ]
                case.contains(member_ids, alice_id, "群成员应包含 Alice")
                case.contains(member_ids, bob_id, "群成员应包含 Bob")
                case.contains(member_ids, charlie_id, "群成员应包含 Charlie")

                updated_name = _unique("groupu")
                update = _ok(
                    case,
                    alice_http.put(
                        f"/api/conversations/{group_id}",
                        json={"name": updated_name, "avatar": "https://example.com/g.png"},
                    ),
                    "更新群信息",
                )
                case.equal(update.get("name"), updated_name, "群名称更新生效")
                case.equal(update.get("avatar"), "https://example.com/g.png", "群头像更新生效")

                add_member = _ok(
                    case,
                    alice_http.post(
                        f"/api/conversations/{group_id}/members",
                        json={"member_ids": [dave_id]},
                    ),
                    "添加群成员 Dave",
                )
                case.contains(
                    [int(item) for item in add_member.get("member_ids") or []],
                    dave_id,
                    "成员列表应包含 Dave",
                )
                removed_member = _ok(
                    case,
                    alice_http.delete(
                        f"/api/conversations/{group_id}/members/{dave_id}"
                    ),
                    "移除群成员 Dave",
                )
                case.equal(removed_member.get("success"), True, "移除成员应成功")

                grant = _ok(
                    case,
                    alice_http.post(
                        f"/api/conversations/{group_id}/members/{bob_id}/admin"
                    ),
                    "授予 Bob 管理员",
                )
                case.equal(grant.get("success"), True, "授权应成功")
                after_grant = _ok(
                    case,
                    alice_http.get(f"/api/conversations/{group_id}/members"),
                    "管理员变更后成员列表",
                )
                bob_role = next(
                    (
                        item.get("role")
                        for item in after_grant.get("members") or []
                        if int(item.get("user_id", 0)) == bob_id
                    ),
                    None,
                )
                case.equal(bob_role, "admin", "Bob 角色应为 admin")

                revoke = _ok(
                    case,
                    alice_http.delete(
                        f"/api/conversations/{group_id}/members/{bob_id}/admin"
                    ),
                    "撤销 Bob 管理员",
                )
                case.equal(revoke.get("success"), True, "撤销管理员应成功")

                leave = _ok(
                    case,
                    charlie_http.post(f"/api/conversations/{group_id}/leave"),
                    "Charlie 退出群聊",
                )
                case.equal(leave.get("success"), True, "退出群聊应成功")

                transfer = _ok(
                    case,
                    alice_http.post(
                        f"/api/conversations/{group_id}/owner", json={"user_id": bob_id}
                    ),
                    "转让群主给 Bob",
                )
                case.truthy(transfer.get("conversation_id"), "转让群主响应应含会话")

                dismiss = _ok(
                    case,
                    bob_http.delete(f"/api/conversations/{group_id}"),
                    "新群主 Bob 解散群聊",
                )
                case.equal(dismiss.get("success"), True, "解散群聊应成功")

            # ── 5. Messaging + WebSocket ───────────────────────────────
            with ctx.case("messaging/ws: 心跳/输入/发送/推送/ACK/已读/历史/时间线/搜索") as case:
                alice_http = env["clients"]["alice"]
                bob_http = env["clients"]["bob"]
                alice_id = env["ids"]["alice"]
                bob_id = env["ids"]["bob"]
                conv_id = env["misc"]["direct_conversation_id"]

                alice_ws = ctx.ws(token=env["accounts"]["alice"], timeout=args.ws_timeout)
                alice_ws.connect()
                bob_ws = env["ws"].get("bob")
                if bob_ws is None or not bob_ws.is_connected():
                    bob_ws = ctx.ws(
                        token=env["accounts"]["bob"], timeout=args.ws_timeout
                    )
                    bob_ws.connect()
                case.truthy(alice_ws.is_connected(), "Alice WS 应连接成功")
                case.truthy(bob_ws.is_connected(), "Bob WS 应连接成功")
                env["ws"]["alice"] = alice_ws
                env["ws"]["bob"] = bob_ws

                # 心跳
                hb_seq = alice_ws.send_heartbeat()
                hb_ack = alice_ws.wait_for_frame(
                    lambda frame: int(frame.payload_dict.get("ack_seq", 0)) == hb_seq,
                    frame_type="SERVER_ACK",
                    timeout=args.ws_timeout,
                )
                case.equal(
                    int(hb_ack.payload.code),
                    0,
                    "心跳应被接受（code=0）",
                )
                case.not_equal(
                    int(hb_ack.payload.status),
                    ws_pb2.ACK_STATUS_REJECTED,
                    "心跳不应被拒绝",
                )

                # 输入状态
                alice_ws.send_typing(conv_id)
                typing = bob_ws.wait_for_frame(
                    lambda frame: int(frame.payload_dict.get("conversation_id", 0))
                    == conv_id,
                    frame_type="PUSH_TYPING",
                    timeout=args.ws_timeout,
                )
                case.equal(
                    int(typing.payload_dict.get("user_id", 0)), alice_id, "typing 用户应为 Alice"
                )

                # 发送消息 → 推送 → 服务端 ACK
                client_msg_id = str(uuid.uuid4())
                content = f"hello e2e {suffix}"
                alice_ws.send_message(
                    conv_id, content, "text", client_msg_id=client_msg_id
                )
                send_record = run.recorder.records[-1]
                send_trace_id = send_record.get("trace_id")
                case.equal(send_record.get("method"), "WS_SEND", "发送记录应为 WS_SEND")
                case.not_equal(send_trace_id, None, "发送帧应带 trace_id")

                ack = alice_ws.wait_for_frame(
                    lambda frame: frame.payload_dict.get("client_msg_id")
                    == client_msg_id,
                    frame_type="SERVER_ACK",
                    timeout=args.ws_timeout,
                )
                case.equal(
                    int(ack.payload.status),
                    ws_pb2.ACK_STATUS_ACCEPTED,
                    "消息应被服务端接受",
                )
                message_id = int(ack.payload.message_id)
                case.truthy(message_id, "SERVER_ACK 应返回 message_id")

                push = bob_ws.wait_for_frame(
                    lambda frame: frame.payload_dict.get("client_msg_id")
                    == client_msg_id,
                    frame_type="PUSH_MESSAGE",
                    timeout=args.ws_timeout,
                )
                case.equal(
                    push.payload_dict.get("content"), content, "推送内容应与发送一致"
                )
                case.equal(
                    int(push.payload_dict.get("sender_id", 0)), alice_id, "推送发送者应为 Alice"
                )
                case.equal(int(push.payload_dict.get("conversation_id", 0)), conv_id, "推送会话一致")
                case.equal(push.trace_id, send_trace_id, "推送 trace_id 应对齐发送链路")
                case.equal(push.origin_trace_id, send_trace_id, "推送 origin_trace_id 应对齐")

                # 客户端 ACK + 已读回执
                bob_ws.send_ack(push.seq)
                case.equal(
                    run.recorder.records[-1].get("method"), "WS_SEND", "ACK 应发送成功"
                )
                receipt_seq = bob_ws.send_read_receipt(conv_id, message_id)
                receipt_ack = bob_ws.wait_for_frame(
                    lambda frame: int(frame.payload_dict.get("ack_seq", 0))
                    == receipt_seq,
                    frame_type="SERVER_ACK",
                    timeout=args.ws_timeout,
                )
                case.equal(
                    int(receipt_ack.payload.code),
                    0,
                    "已读回执应被接受（code=0）",
                )
                case.not_equal(
                    int(receipt_ack.payload.status),
                    ws_pb2.ACK_STATUS_REJECTED,
                    "已读回执不应被拒绝",
                )

                # 历史 + 已读状态落库
                def history_ready():
                    resp = alice_http.get(
                        f"/api/conversations/history/{conv_id}",
                        params={"limit": 50},
                    )
                    if not resp.is_api_ok():
                        return False, {"status": resp.status_code, "body": resp.body}
                    data = resp.data or {}
                    messages = data.get("messages") or []
                    matched = [
                        item
                        for item in messages
                        if item.get("client_msg_id") == client_msg_id
                    ]
                    read_states = data.get("read_states") or []
                    bob_read = any(
                        int(item.get("user_id", 0)) == bob_id
                        and int(item.get("last_read_message_id", 0)) == message_id
                        for item in read_states
                    )
                    return bool(matched) and bob_read, {
                        "matched": matched[:1],
                        "read_states": read_states,
                    }

                case.eventually(
                    history_ready,
                    timeout=8.0,
                    interval=0.4,
                    description="历史消息与 Bob 已读回执落库",
                )

                # 时间线拉取
                timeline = _ok(
                    case,
                    alice_http.get(
                        f"/api/conversations/timeline/{conv_id}",
                        params={"after_cursor": 0, "limit": 50},
                    ),
                    "时间线拉取",
                )
                timeline_messages = timeline.get("messages") or []
                timeline_match = [
                    item
                    for item in timeline_messages
                    if item.get("client_msg_id") == client_msg_id
                ]
                case.truthy(timeline_match, "时间线应包含已发送消息")
                case.truthy(
                    int(timeline.get("latest_cursor", 0)) >= 1,
                    "时间线 latest_cursor 应至少为 1",
                )

                # 统一搜索
                # 统一搜索（引用-only 契约）
                def search_ready():
                    resp = alice_http.get(
                        "/api/search",
                        params={
                            "q": env["accounts"]["alice"].username,
                            "scope": "users,friends,conversations",
                            "limit": 20,
                        },
                    )
                    if not resp.is_api_ok():
                        return False, {"status": resp.status_code, "body": resp.body}
                    data = resp.data or {}
                    hits = data.get("hits") or []
                    ok = any(
                        item.get("source_type") == "user"
                        and str(item.get("source_id", ""))
                        == str(env["ids"]["alice"])
                        and int(item.get("user_id", 0)) == env["ids"]["alice"]
                        for item in hits
                    ) and all("snippet" not in item for item in hits)
                    ok = ok and "users" not in data and "messages" not in data
                    return ok, {"hits": hits[:3], "has_more": data.get("has_more")}

                case.eventually(
                    search_ready,
                    timeout=5.0,
                    interval=0.4,
                    description="统一搜索命中 Alice 且仅返回引用",
                )

                def application_search_ready():
                    resp = alice_http.get(
                        "/api/search",
                        params={
                            "q": env["accounts"]["alice"].username,
                            "scope": "friend_applications",
                            "limit": 20,
                        },
                    )
                    if not resp.is_api_ok():
                        return False, {"status": resp.status_code, "body": resp.body}
                    hits = (resp.data or {}).get("hits") or []
                    expected = f"{env['ids']['alice']}:{env['ids']['bob']}"
                    ok = any(
                        item.get("source_type") == "friend_application"
                        and str(item.get("source_id", "")) == expected
                        for item in hits
                    )
                    return ok, {"hits": hits[:3]}

                case.eventually(
                    application_search_ready,
                    timeout=5.0,
                    interval=0.4,
                    description="好友申请 scope 命中 Alice→Bob",
                )

                alice_ws.disconnect()
                bob_ws.disconnect()
                env["ws"].pop("alice", None)
                env["ws"].pop("bob", None)

            # ── 6. Attachments ─────────────────────────────────────────
            with ctx.case("attachments: 初始化/预签名上传/完成/查询/下载") as case:
                alice_http = env["clients"]["alice"]
                conv_id = env["misc"]["direct_conversation_id"]
                content = ("e2e attachment payload " + suffix).encode("utf-8")
                file_id, complete = _upload_and_complete(
                    case, ctx, alice_http, conv_id, content, f"e2e_{suffix}.txt"
                )
                env["misc"]["file_id"] = file_id
                case.equal(
                    int(complete.get("owner_id", 0)),
                    env["ids"]["alice"],
                    "附件 owner 应为 Alice",
                )

                fetched = _ok(
                    case,
                    alice_http.get(f"/api/attachments/{file_id}"),
                    "查询附件",
                )
                case.equal(fetched.get("file_id"), file_id, "附件 file_id 一致")
                case.equal(fetched.get("status"), "uploaded", "附件状态 uploaded")

                download = _ok(
                    case,
                    alice_http.get(f"/api/attachments/{file_id}/download"),
                    "获取附件下载授权",
                )
                case.truthy(download.get("url"), "下载授权应返回 url")
                with ctx.trace_step(
                    "GET presigned download url",
                    method="GET",
                    url="presigned://s3/download",
                    request_summary={"file_id": file_id},
                ) as step:
                    get_resp = requests.get(
                        download["url"],
                        headers=download.get("headers") or {},
                        timeout=10,
                    )
                    step["status"] = get_resp.status_code
                    step["response_summary"] = {"bytes": len(get_resp.content)}
                    step["ok"] = get_resp.status_code == 200
                case.equal(get_resp.status_code, 200, "预签名下载应返回 200")
                case.equal(get_resp.content, content, "下载内容应与上传一致")

            # ── 7. User bots + Bot OpenAPI ─────────────────────────────
            with ctx.case("bots: 个人 Bot 管理 + Bot OpenAPI 消息/已读/Webhook/附件下载") as case:
                alice_http = env["clients"]["alice"]
                alice_id = env["ids"]["alice"]
                bob_id = env["ids"]["bob"]
                bot_email = f"e2e_bot_{suffix}@aim.dev"
                bot_nick = _unique("bot")

                created_bot = _ok(
                    case,
                    alice_http.post(
                        "/api/user/bots", json={"email": bot_email, "nickname": bot_nick}
                    ),
                    "创建个人 Bot",
                )
                bot_id = int(created_bot["bot"]["bot_user_id"])
                case.equal(
                    int(created_bot["bot"].get("owner_user_id", 0)),
                    alice_id,
                    "Bot owner 应为 Alice",
                )
                case.equal(created_bot["bot"].get("nickname"), bot_nick, "Bot 昵称一致")
                env["misc"]["bot_id"] = bot_id

                bots = _ok(case, alice_http.get("/api/user/bots"), "Bot 列表")
                case.contains(
                    [int(item.get("bot_user_id", 0)) for item in bots.get("bots") or []],
                    bot_id,
                    "Bot 列表应包含新 Bot",
                )

                bot_detail = _ok(
                    case, alice_http.get(f"/api/user/bots/{bot_id}"), "Bot 详情"
                )
                case.equal(bot_detail["bot"].get("nickname"), bot_nick, "Bot 详情昵称一致")

                new_nick = _unique("botv2")
                updated = _ok(
                    case,
                    alice_http.put(
                        f"/api/user/bots/{bot_id}",
                        json={"nickname": new_nick, "avatar": "https://example.com/bot.png"},
                    ),
                    "更新 Bot 资料",
                )
                case.equal(updated["bot"].get("nickname"), new_nick, "Bot 昵称更新生效")

                disabled = _ok(
                    case,
                    alice_http.post(f"/api/user/bots/{bot_id}/disable"),
                    "禁用 Bot",
                )
                case.not_equal(disabled["bot"].get("status"), 1, "禁用后 status 不应为启用")
                enabled = _ok(
                    case,
                    alice_http.post(f"/api/user/bots/{bot_id}/enable"),
                    "启用 Bot",
                )
                case.equal(enabled["bot"].get("status"), 1, "启用后 status 应为 1")

                token_resp = _ok(
                    case,
                    alice_http.post(
                        f"/api/user/bots/{bot_id}/tokens",
                        json={
                            "name": "e2e-token",
                            "actions": BOT_ACTIONS,
                        },
                    ),
                    "创建 Bot Token",
                )
                token_id = int(token_resp["token"]["token_id"])
                bot_token = str(token_resp.get("plaintext_token") or "")
                case.truthy(bot_token, "创建 Token 应返回明文")
                case.equal(len(token_resp["token"].get("actions") or []), len(BOT_ACTIONS), "Token action 数一致")

                tokens = _ok(
                    case,
                    alice_http.get(f"/api/user/bots/{bot_id}/tokens"),
                    "Bot Token 列表",
                )
                case.contains(
                    [int(item.get("token_id", 0)) for item in tokens.get("tokens") or []],
                    token_id,
                    "Token 列表应包含新建 Token",
                )

                token_updated = _ok(
                    case,
                    alice_http.put(
                        f"/api/user/bots/{bot_id}/tokens/{token_id}",
                        json={"name": "e2e-token-updated", "actions": BOT_ACTIONS},
                    ),
                    "更新 Bot Token",
                )
                case.equal(
                    token_updated["token"].get("name"),
                    "e2e-token-updated",
                    "Token 名称更新生效",
                )

                rotated = _ok(
                    case,
                    alice_http.post(
                        f"/api/user/bots/{bot_id}/tokens/{token_id}/rotate"
                    ),
                    "轮换 Bot Token",
                )
                new_token_id = int(rotated["token"]["token_id"])
                new_bot_token = str(rotated.get("plaintext_token") or "")
                case.not_equal(new_token_id, token_id, "轮换后 token_id 应变化")
                case.truthy(new_bot_token, "轮换应返回新明文")

                # 旧 token 应失效
                old_bot_http = ctx.http(
                    headers={"Authorization": f"Bot {bot_token}"}, name="bot-old"
                )
                old_me = old_bot_http.get("/api/bot/v1/me")
                case.api_error(old_me, code=40111, message="轮换后旧 Bot Token 应失效")

                bot_http = ctx.http(
                    headers={"Authorization": f"Bot {new_bot_token}"}, name="bot"
                )
                me = _ok(case, bot_http.get("/api/bot/v1/me"), "Bot 获取自身信息")
                case.equal(
                    me["bot"].get("bot_user_id"), str(bot_id), "bot_user_id 一致"
                )
                case.equal(me["bot"].get("nickname"), new_nick, "Bot 昵称一致")
                case.contains(me["bot"].get("scopes") or [], "bot.self.read", "包含 self.read scope")

                # 群聊 + 添加 Bot（用于 Bot OpenAPI 消息/附件）
                bot_group = _ok(
                    case,
                    alice_http.post(
                        "/api/conversations/group",
                        json={"member_ids": [bob_id], "name": _unique("botgroup")},
                    ),
                    "创建含 Bot 的群聊",
                )
                bot_group_id = int(bot_group["conversation_id"])
                _ok(
                    case,
                    alice_http.post(
                        f"/api/user/bots/{bot_id}/conversations/{bot_group_id}"
                    ),
                    "将 Bot 加入群聊",
                )
                bot_group_members = _ok(
                    case,
                    alice_http.get(f"/api/conversations/{bot_group_id}/members"),
                    "Bot 群聊成员列表",
                )
                case.contains(
                    [
                        int(item.get("user_id", 0))
                        for item in bot_group_members.get("members") or []
                    ],
                    bot_id,
                    "群成员应包含 Bot",
                )

                direct_bot = _ok(
                    case,
                    alice_http.post(f"/api/user/bots/{bot_id}/direct-conversation"),
                    "创建 Bot 单聊",
                )
                bot_direct_id = int(direct_bot["conversation_id"])
                case.equal(direct_bot.get("conversation_type"), "direct", "Bot 单聊类型正确")

                actions = _ok(case, alice_http.get("/api/user/bot-actions"), "Bot actions 列表")
                case.truthy(actions.get("actions"), "Bot actions 应非空")
                events = _ok(case, alice_http.get("/api/user/bot-events"), "Bot events 列表")
                event_names = [item.get("event") for item in events.get("events") or []]
                case.contains(event_names, "message.created", "Bot events 应包含 message.created")

                # Bot 会话列表
                bot_convs = _ok(
                    case, bot_http.get("/api/bot/v1/conversations"), "Bot 会话列表"
                )
                bot_conv_ids = [
                    str(item.get("conversation_id"))
                    for item in bot_convs.get("conversations") or []
                ]
                case.contains(bot_conv_ids, str(bot_group_id), "Bot 会话列表应包含群聊")
                case.contains(bot_conv_ids, str(bot_direct_id), "Bot 会话列表应包含单聊")

                # Bot 发送消息 → 历史/已读
                bot_client_msg_id = str(uuid.uuid4())
                sent = _ok(
                    case,
                    bot_http.post(
                        "/api/bot/v1/messages",
                        json={
                            "conversation_id": str(bot_direct_id),
                            "message_type": "text",
                            "content": f"hello from bot {suffix}",
                            "client_msg_id": bot_client_msg_id,
                        },
                    ),
                    "Bot 发送消息",
                )
                case.equal(
                    sent.get("client_msg_id"),
                    bot_client_msg_id,
                    "Bot 发送返回 client_msg_id 一致",
                )
                bot_message_id = str(sent.get("message_id") or "")
                case.truthy(bot_message_id, "Bot 发送应返回 message_id")

                def bot_history_ready():
                    resp = bot_http.get(
                        f"/api/bot/v1/conversations/{bot_direct_id}/history",
                        params={"limit": 50},
                    )
                    if not resp.is_api_ok():
                        return False, {"status": resp.status_code, "body": resp.body}
                    messages = (resp.data or {}).get("messages") or []
                    matched = [
                        item
                        for item in messages
                        if item.get("client_msg_id") == bot_client_msg_id
                    ]
                    return bool(matched), {"matched": matched[:1]}

                case.eventually(
                    bot_history_ready,
                    timeout=8.0,
                    interval=0.4,
                    description="Bot 消息落库历史",
                )

                members = _ok(
                    case,
                    bot_http.get(f"/api/bot/v1/conversations/{bot_direct_id}/members"),
                    "Bot 查看会话成员",
                )
                member_user_ids = [
                    str(item.get("user_id"))
                    for item in members.get("members") or []
                ]
                case.contains(member_user_ids, str(alice_id), "Bot 会话成员应包含 Alice")
                case.contains(member_user_ids, str(bot_id), "Bot 会话成员应包含 Bot")

                mark = _ok(
                    case,
                    bot_http.post(
                        f"/api/bot/v1/conversations/{bot_direct_id}/read-receipt",
                        json={"last_read_message_id": bot_message_id},
                    ),
                    "Bot 上报已读",
                )
                case.equal(
                    str(mark.get("read_state", {}).get("last_read_message_id")),
                    bot_message_id,
                    "Bot 已读游标一致",
                )
                read_states = _ok(
                    case,
                    bot_http.get(
                        f"/api/bot/v1/conversations/{bot_direct_id}/read-states"
                    ),
                    "Bot 读取已读状态",
                )
                case.truthy(
                    any(
                        str(item.get("user_id")) == str(bot_id)
                        and str(item.get("last_read_message_id")) == bot_message_id
                        for item in read_states.get("read_states") or []
                    ),
                    "Bot 已读状态应包含自身游标",
                )

                # Webhook 生命周期
                webhook_get = _ok(
                    case, bot_http.get("/api/bot/v1/webhook"), "获取 Webhook 配置"
                )
                case.equal(webhook_get.get("configured"), False, "初始未配置 Webhook")
                webhook_set = _ok(
                    case,
                    bot_http.put(
                        "/api/bot/v1/webhook",
                        json={
                            "url": "https://example.com/aim/webhook",
                            "events": ["message.created"],
                            "rotate_secret": True,
                        },
                    ),
                    "设置 Webhook",
                )
                case.equal(
                    webhook_set["webhook"].get("url"),
                    "https://example.com/aim/webhook",
                    "Webhook URL 一致",
                )
                case.contains(
                    webhook_set["webhook"].get("events") or [],
                    "message.created",
                    "Webhook 订阅 message.created",
                )
                case.truthy(
                    webhook_set.get("plaintext_secret"), "设置 Webhook 应返回明文 secret"
                )
                webhook_after = _ok(
                    case, bot_http.get("/api/bot/v1/webhook"), "读取已配置 Webhook"
                )
                case.equal(webhook_after.get("configured"), True, "Webhook 已配置")
                webhook_deleted = _ok(
                    case, bot_http.delete("/api/bot/v1/webhook"), "删除 Webhook"
                )
                case.equal(webhook_deleted.get("deleted"), True, "Webhook 删除成功")

                # Bot 附件下载（群内上传附件，Bot 是群成员）
                attachment_bytes = ("bot attachment " + suffix).encode("utf-8")
                bot_file_id, _ = _upload_and_complete(
                    case, ctx, alice_http, bot_group_id, attachment_bytes, f"bot_{suffix}.txt"
                )
                bot_download = _ok(
                    case,
                    bot_http.get(f"/api/bot/v1/attachments/{bot_file_id}/download"),
                    "Bot 获取附件下载授权",
                )
                case.truthy(bot_download.get("url"), "Bot 下载授权应返回 url")
                with ctx.trace_step(
                    "GET bot presigned download url",
                    method="GET",
                    url="presigned://s3/bot-download",
                    request_summary={"file_id": bot_file_id},
                ) as step:
                    bot_get = requests.get(
                        bot_download["url"],
                        headers=bot_download.get("headers") or {},
                        timeout=10,
                    )
                    step["status"] = bot_get.status_code
                    step["response_summary"] = {"bytes": len(bot_get.content)}
                    step["ok"] = bot_get.status_code == 200
                case.equal(bot_get.status_code, 200, "Bot 预签名下载应返回 200")
                case.equal(bot_get.content, attachment_bytes, "Bot 下载内容一致")

                # 撤销 Token 后失效，删除 Bot
                revoked = _ok(
                    case,
                    alice_http.delete(
                        f"/api/user/bots/{bot_id}/tokens/{new_token_id}"
                    ),
                    "撤销 Bot Token",
                )
                case.equal(revoked.get("revoked"), True, "撤销 Token 应返回 revoked=true")
                revoked_me = bot_http.get("/api/bot/v1/me")
                case.api_error(revoked_me, code=40111, message="撤销后 Bot Token 应失效")

                dismissed = _ok(
                    case,
                    alice_http.delete(f"/api/conversations/{bot_group_id}"),
                    "清理 Bot 群聊",
                )
                case.equal(dismissed.get("success"), True, "清理群聊成功")

                deleted_bot = _ok(
                    case,
                    alice_http.delete(f"/api/user/bots/{bot_id}"),
                    "删除 Bot",
                )
                case.equal(deleted_bot.get("deleted"), True, "删除 Bot 成功")

            # ── 8. Logout cleanup ──────────────────────────────────────
            if not args.no_logout:
                with ctx.case("auth: 登出全部测试用户") as case:
                    for role in ("alice", "bob", "charlie", "dave"):
                        client = env["clients"].get(role)
                        if client is None:
                            continue
                        resp = client.post("/api/auth/logout")
                        _ok(case, resp, f"logout {role}")


    print(f"E2E status: {run.status}")
    return 0 if run.status == "passed" else 1


if __name__ == "__main__":
    raise SystemExit(main())
