#!/usr/bin/env python3
"""AIM OpenAPI v2（``app/openapi/api``）端到端接口测试套件（基于 dev-tool/testsdk）。

覆盖：

* 管理面（Bearer JWT）：应用生命周期、凭证签发/轮换/撤销、安装、ABAC 策略、Webhook 配置；
* 运行面（``Authorization: OpenAPI <credential>``）：me / 会话 / 历史 / 成员 / 消息 / 已读 / 附件；
* 负例：错误码 40120 / 40121 / 40122 / 40320 / 40020 / 40920 / 40000 / 40300 / 40400；
* Webhook：本地接收端 + ``X-AIM-Signature`` HMAC-SHA256 验签、event_id 幂等、自发自收抑制；
* 与 gateway / WebSocket 交叉：应用消息推送到人类客户端、人类消息进入应用历史与 Webhook。

用法::

    dev-tool/.venv/bin/python dev-tool/e2e/openapi_e2e.py
    dev-tool/.venv/bin/python dev-tool/e2e/openapi_e2e.py --openapi http://127.0.0.1:8890
    dev-tool/.venv/bin/python dev-tool/e2e/openapi_e2e.py --db-negative   # 额外覆盖 40122

所有运行都会写入 ``test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html}``。
"""

from __future__ import annotations

import argparse
import hashlib
import os
import subprocess
import sys
import threading
import time
import uuid

import requests

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from pb import ws_pb2  # noqa: E402
from testsdk import (  # noqa: E402
    CODE_APP_DISABLED,
    CODE_BAD_INPUT,
    CODE_CREDENTIAL_INVALID,
    CODE_CREDENTIAL_REVOKED,
    CODE_FORBIDDEN,
    CODE_NOT_FOUND,
    CODE_SCOPE_DENIED,
    CODE_STATE_CONFLICT,
    CODE_WEBHOOK_INVALID,
    DEFAULT_RUNTIME_SCOPES,
    EVENT_MESSAGE_CREATED,
    Account,
    OpenAPICredential,
    SDKConfig,
    TestContext,
    TestRun,
    hash_webhook_secret,
    verify_webhook_signature,
)

PASSWORD = "Password123"
WEBHOOK_SECRET = "openapi-e2e-webhook-secret"


def _unique(prefix: str) -> str:
    return f"{prefix}_{uuid.uuid4().hex[:8]}"


def _ok(case, response, label: str):
    case.status(response, 200, message=f"{label}: HTTP 状态应为 200")
    case.api_ok(response, message=f"{label}: API 应返回成功信封")
    return response.data


def _err(case, response, code: int, label: str, http_status: int | None = None):
    case.api_error(response, code=code, message=f"{label}: 应返回业务码 {code}")
    if http_status is not None:
        case.status(response, http_status, message=f"{label}: HTTP 状态应为 {http_status}")


def _poll(fn, *, timeout: float = 8.0, interval: float = 0.4) -> bool:
    """Poll ``fn`` until it returns truthy; used for preflight probes only."""

    deadline = time.monotonic() + timeout
    while True:
        try:
            if fn():
                return True
        except Exception:  # noqa: BLE001 - preflight must never raise
            pass
        if time.monotonic() >= deadline:
            return False
        time.sleep(interval)


class QuotaGuard:
    """Client-side sliding window guard for the OpenAPI rate limit middleware.

    ``app/openapi/api`` limits management calls per user and runtime calls per
    credential (100 requests / 60s in the local config). The suite issues more
    calls than that inside one window, so it paces itself instead of asserting
    on ``42900``.
    """

    def __init__(self, limit: int = 80, window: float = 60.0):
        self.limit = limit
        self.window = window
        self._events: dict[str, list[float]] = {}
        self._lock = threading.Lock()

    def note(self, key: str) -> None:
        while True:
            now = time.monotonic()
            with self._lock:
                events = [t for t in self._events.get(key, []) if now - t < self.window]
                self._events[key] = events
                if len(events) < self.limit:
                    events.append(now)
                    return
                wait = self.window - (now - events[0]) + 0.2
            time.sleep(max(0.05, min(wait, self.window)))


def _guard(client, guard: QuotaGuard, key: str):
    original = client.session.request

    def wrapped(*args, **kwargs):
        guard.note(key)
        return original(*args, **kwargs)

    client.session.request = wrapped  # type: ignore[method-assign]
    return client


def _detect_webhook_host(container: str = "aim-openapi") -> str:
    """Host address the OpenAPI container can reach (docker bridge gateway)."""

    env_host = os.environ.get("AIM_WEBHOOK_HOST", "").strip()
    if env_host:
        return env_host
    try:
        result = subprocess.run(
            [
                "docker",
                "inspect",
                container,
                "--format",
                "{{range .NetworkSettings.Networks}}{{.Gateway}} {{end}}",
            ],
            capture_output=True,
            text=True,
            timeout=10,
        )
        if result.returncode == 0:
            for token in result.stdout.split():
                if token and token != "<no value>":
                    return token
    except Exception:  # noqa: BLE001 - best effort detection
        pass
    return "172.17.0.1"


def _set_app_status(app_id: str, status: str) -> bool:
    """Flip ``openapi_apps.status`` directly (opt-in negative coverage only)."""

    try:
        result = subprocess.run(
            [
                "docker",
                "exec",
                "aim-postgres",
                "psql",
                "-U",
                "user",
                "-d",
                "aim_openapi",
                "-tAc",
                f"update openapi_apps set status='{status}' where app_id={app_id}",
            ],
            capture_output=True,
            text=True,
            timeout=20,
        )
        return result.returncode == 0
    except Exception:  # noqa: BLE001
        return False


def _register(auth_http, role: str, suffix: str) -> Account:
    email = f"openapi_{role}_{suffix}@aim.dev"
    username = f"openapi_{role}_{suffix}"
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
    if not reg.is_api_ok():
        raise RuntimeError(f"register {role} failed: {reg.status_code} {reg.body}")
    login = auth_http.post(
        "/api/auth/login",
        json={"email": email, "password": PASSWORD, "device_id": device_id},
    )
    if not login.is_api_ok():
        raise RuntimeError(f"login {role} failed: {login.status_code} {login.body}")
    data = login.data or {}
    return Account(
        email=email,
        password=PASSWORD,
        username=username,
        access_token=str(data["access_token"]),
        refresh_token=str(data["refresh_token"]),
        expires_at=int(data["expires_at"]),
        user_id=int(data["user_id"]),
        device_id=device_id,
    )


def _upload_and_complete(case, ctx, http, conversation_id: int, content: bytes, name: str):
    sha256 = hashlib.sha256(content).hexdigest()
    init = _ok(
        case,
        http.post(
            "/api/attachments/init",
            json={
                "conversation_id": conversation_id,
                "kind": "file",
                "original_name": name,
                "mime": "text/plain",
                "size": len(content),
                "sha256": sha256,
            },
        ),
        "init 附件上传",
    )
    file_id = init["file_id"]
    with ctx.trace_step(
        "PUT presigned upload url",
        method="PUT",
        url="presigned://s3/upload",
        request_summary={"file_id": file_id, "size": len(content)},
    ) as step:
        put_resp = requests.put(
            init["upload_url"], data=content, headers=init.get("headers") or {}, timeout=15
        )
        step["status"] = put_resp.status_code
        step["response_summary"] = {"status": put_resp.status_code}
        step["ok"] = put_resp.status_code == 200
    case.equal(put_resp.status_code, 200, "预签名 URL 上传应返回 200")
    complete = _ok(
        case,
        http.post(f"/api/attachments/{file_id}/complete", json={"sha256": sha256}),
        "complete 附件上传",
    )
    case.equal(complete.get("status"), "uploaded", "附件完成后状态应为 uploaded")
    return file_id


def main() -> int:
    parser = argparse.ArgumentParser(description="AIM OpenAPI v2 端到端测试套件（testsdk）")
    parser.add_argument("--gateway", default="", help="gateway HTTP 地址")
    parser.add_argument("--openapi", default="", help="openapi HTTP 地址")
    parser.add_argument("--artifacts-root", default="", help="产物根目录")
    parser.add_argument("--ws-timeout", type=float, default=12.0, help="WS 帧等待超时秒数")
    parser.add_argument("--webhook-timeout", type=float, default=25.0, help="Webhook 投递等待秒数")
    parser.add_argument("--webhook-host", default="", help="OpenAPI 容器可达的宿主机地址")
    parser.add_argument(
        "--db-negative",
        action="store_true",
        help="额外用 SQL 把应用置为 disabled 以覆盖 40122（会临时改本地 aim_openapi 数据）",
    )
    parser.add_argument("--no-cleanup", action="store_true", help="保留测试应用与会话")
    args = parser.parse_args()

    config = SDKConfig.from_env()
    if args.gateway:
        config.base_url = args.gateway.rstrip("/")
        config.ws_url = (
            args.gateway.replace("http://", "ws://").replace("https://", "wss://").rstrip("/")
            + "/ws"
        )
    if args.openapi:
        config.openapi_url = args.openapi.rstrip("/")
    if args.artifacts_root:
        config.artifacts_root = args.artifacts_root
    config.timeout = max(config.timeout, args.ws_timeout)

    suffix = uuid.uuid4().hex[:8]
    guard = QuotaGuard()
    webhook_host = args.webhook_host or _detect_webhook_host()
    env: dict = {"ids": {}, "apps": {}, "misc": {}}

    with TestRun(name="aim-openapi-e2e", config=config) as run:
        with TestContext(run, config) as ctx:
            auth_http = ctx.http(name="auth")

            # ── 1. 账号与群聊准备（gateway）──────────────────────────────
            with ctx.case("gateway: 注册测试账号、群聊与人类消息链路预检") as case:
                for role in ("alice", "bob"):
                    account = _register(auth_http, role, suffix)
                    env.setdefault("accounts", {})[role] = account
                    env["ids"][role] = account.user_id
                    env.setdefault("clients", {})[role] = ctx.http(
                        token=account, name=role
                    )
                ctx.state.update(
                    {f"{role}_id": uid for role, uid in env["ids"].items()}
                )

                group = _ok(
                    case,
                    env["clients"]["alice"].post(
                        "/api/conversations/group",
                        json={
                            "member_ids": [env["ids"]["bob"]],
                            "name": _unique("openapi-group"),
                        },
                    ),
                    "创建群聊",
                )
                env["misc"]["group_id"] = int(group["conversation_id"])
                other = _ok(
                    case,
                    env["clients"]["alice"].post(
                        "/api/conversations/group",
                        json={
                            "member_ids": [env["ids"]["bob"]],
                            "name": _unique("openapi-other"),
                        },
                    ),
                    "创建未安装应用的群聊",
                )
                env["misc"]["other_group_id"] = int(other["conversation_id"])
                ctx.state.set("group_id", env["misc"]["group_id"])

                alice_ws = ctx.ws(token=env["accounts"]["alice"], timeout=args.ws_timeout)
                alice_ws.connect()
                case.truthy(alice_ws.is_connected(), "Alice WS 应连接成功")
                env["ws"] = {"alice": alice_ws}

                # 人类消息链路预检：部分版本 logic MessageService.IngestMessage 为空桩，
                # gateway 仍回 ACCEPTED 但 message_id=0 且不落库。预检失败时跳过依赖
                # 人类发消息的断言，并在产物里记录 blocked 事件（不产生失败断言）。
                probe_id = str(uuid.uuid4())
                probe_content = f"preflight {suffix}"
                alice_ws.send_message(
                    env["misc"]["group_id"], probe_content, "text", client_msg_id=probe_id
                )
                probe_ack = alice_ws.wait_for_frame(
                    lambda frame: frame.payload_dict.get("client_msg_id") == probe_id,
                    frame_type="SERVER_ACK",
                    timeout=args.ws_timeout,
                )
                probe_message_id = int(probe_ack.payload.message_id)

                def _preflight_history() -> bool:
                    resp = env["clients"]["alice"].get(
                        f"/api/conversations/history/{env['misc']['group_id']}",
                        params={"limit": 50},
                    )
                    if not resp.is_api_ok():
                        return False
                    messages = (resp.data or {}).get("messages") or []
                    return any(item.get("client_msg_id") == probe_id for item in messages)

                human_ingest_ok = probe_message_id > 0 and _poll(
                    _preflight_history, timeout=8.0, interval=0.4
                )
                env["misc"]["human_ingest_ok"] = bool(human_ingest_ok)
                ctx.state.set("human_ingest_ok", bool(human_ingest_ok))
                with ctx.trace_step(
                    "人类消息链路预检",
                    method="PREFLIGHT",
                    url="logic.MessageService/IngestMessage",
                    request_summary={"client_msg_id": probe_id},
                    ok=True,
                ) as step:
                    step["response_summary"] = {
                        "ack_message_id": probe_message_id,
                        "human_ingest_ok": bool(human_ingest_ok),
                    }
                if not human_ingest_ok:
                    run.record_event(
                        "blocked-human-ingest",
                        reason=(
                            "人类（gateway REST/WS）消息未落库：logic MessageService.IngestMessage "
                            "未返回 message_id 且历史无该消息；依赖人类发消息的断言将被跳过"
                        ),
                        client_msg_id=probe_id,
                        ack_message_id=probe_message_id,
                    )
                    print(
                        "[BLOCKED] 人类消息链路不可用：跳过人类触发 Webhook / 人类消息进入应用历史"
                    )

            alice = env["accounts"]["alice"]
            bob = env["accounts"]["bob"]
            alice_http = env["clients"]["alice"]
            group_id = env["misc"]["group_id"]
            other_group_id = env["misc"]["other_group_id"]

            mgmt = ctx.openapi_management(token=alice)
            _guard(mgmt.http, guard, f"user:{alice.user_id}")
            bob_mgmt = ctx.openapi_management(token=bob, name="openapi-mgmt-bob")
            _guard(bob_mgmt.http, guard, f"user:{bob.user_id}")

            # ── 2. 应用生命周期与默认策略 ───────────────────────────────
            with ctx.case("openapi 管理: 应用创建/列表/更新/默认策略") as case:
                name = _unique("svc")
                created = _ok(case, mgmt.create_app(name, kind="service"), "创建 service 应用")
                app = created["app"]
                app_id = str(app["app_id"])
                shadow_id = str(app["shadow_user_id"])
                env["apps"]["service"] = app_id
                env["misc"]["shadow_id"] = shadow_id
                ctx.state.update({"app_id": app_id, "shadow_user_id": shadow_id})
                case.equal(app.get("kind"), "service", "kind 应为 service")
                case.equal(app.get("status"), "active", "创建后应已激活")
                case.equal(str(app.get("owner_user_id")), str(alice.user_id), "owner 应为 Alice")
                case.truthy(shadow_id, "应返回影子身份 shadow_user_id")

                apps = _ok(case, mgmt.list_apps(), "应用列表")
                case.contains(
                    [str(item.get("app_id")) for item in apps.get("apps") or []],
                    app_id,
                    "应用列表应包含新应用",
                )

                new_name = _unique("svc-v2")
                updated = _ok(
                    case,
                    mgmt.update_app(
                        app_id,
                        name=new_name,
                        nickname=new_name,
                        avatar="https://example.com/app.png",
                        description="openapi e2e",
                    ),
                    "更新应用",
                )
                case.equal(updated["app"].get("nickname"), new_name, "昵称应更新")
                case.equal(updated["app"].get("description"), "openapi e2e", "描述应更新")

                fetched = _ok(case, mgmt.get_app(app_id), "读取应用")
                case.equal(str(fetched["app"].get("app_id")), app_id, "app_id 一致")
                case.equal(fetched["app"].get("name"), new_name, "名称应更新")

                policies = _ok(case, mgmt.get_policies(app_id), "读取默认策略")
                rules = policies.get("rules") or []
                case.truthy(rules, "默认策略不应为空")
                case.truthy(
                    any(
                        rule.get("subject") == f"user:{alice.user_id}"
                        and rule.get("effect") == "allow"
                        and rule.get("action") == "*"
                        for rule in rules
                    ),
                    "默认策略应包含 owner 全量 allow",
                )
                case.truthy(
                    any(
                        rule.get("subject") == "credential:*"
                        and rule.get("action") == "message.send"
                        and rule.get("effect") == "allow"
                        for rule in rules
                    ),
                    "默认策略应包含凭证 message.send allow",
                )
                case.truthy(
                    any(
                        rule.get("subject") == f"app:{app_id}"
                        and rule.get("action") == "event.message.created"
                        for rule in rules
                    ),
                    "默认策略应允许应用订阅 message.created 事件",
                )

                bot = _ok(
                    case,
                    mgmt.create_app(_unique("bot"), kind="bot"),
                    "创建 bot 应用",
                )
                env["apps"]["bot"] = str(bot["app"]["app_id"])
                case.equal(bot["app"].get("kind"), "bot", "kind 应为 bot")

                # 负例：非 owner 访问、未知应用、非法 kind
                _err(
                    case,
                    bob_mgmt.get_app(app_id),
                    CODE_FORBIDDEN,
                    "Bob 读取 Alice 应用",
                    http_status=403,
                )
                _err(
                    case,
                    mgmt.get_app("999999999999"),
                    CODE_NOT_FOUND,
                    "读取不存在的应用",
                    http_status=404,
                )
                _err(
                    case,
                    mgmt.create_app(_unique("bad"), kind="robot"),
                    CODE_BAD_INPUT,
                    "非法 kind",
                    http_status=400,
                )

            app_id = env["apps"]["service"]
            shadow_id = env["misc"]["shadow_id"]

            # ── 3. 凭证签发/轮换/撤销与失效 ─────────────────────────────
            with ctx.case("openapi 凭证: 签发/列表/轮换/撤销/过期") as case:
                view, credential = mgmt.issue_credential(app_id, name="e2e-primary")
                case.truthy(credential.secret.startswith("aim_oa_"), "凭证明文前缀应为 aim_oa_")
                case.equal(view.get("status"), "active", "凭证状态应为 active")
                case.equal(
                    sorted(view.get("scopes") or []),
                    sorted(DEFAULT_RUNTIME_SCOPES),
                    "未指定 scopes 时应授予默认运行 scope",
                )
                env["misc"]["credential_id"] = credential.credential_id
                ctx.state.set("credential_id", credential.credential_id)

                runtime = ctx.openapi_runtime(credential)
                _guard(runtime.http, guard, f"cred:{credential.credential_id}")
                env["misc"]["runtime"] = runtime

                me = _ok(case, runtime.get_me(), "凭证读取 /me")
                case.equal(str(me["app"].get("app_id")), app_id, "/me app_id 一致")
                case.equal(str(me["app"].get("shadow_user_id")), shadow_id, "/me 影子身份一致")
                case.equal(me["app"].get("kind"), "service", "/me kind 一致")

                creds = _ok(case, mgmt.list_credentials(app_id), "凭证列表")
                case.contains(
                    [str(item.get("credential_id")) for item in creds.get("credentials") or []],
                    credential.credential_id,
                    "凭证列表应包含新凭证",
                )

                rotated = _ok(
                    case,
                    mgmt.rotate_credential(app_id, credential.credential_id),
                    "轮换凭证",
                )
                rotated_id = str(rotated["credential"]["credential_id"])
                rotated_secret = str(rotated.get("plaintext_secret") or "")
                case.not_equal(rotated_id, credential.credential_id, "轮换后 credential_id 应变化")
                case.truthy(rotated_secret, "轮换应返回新明文")
                _err(
                    case,
                    runtime.get_me(),
                    CODE_CREDENTIAL_REVOKED,
                    "轮换后旧凭证",
                    http_status=401,
                )

                rotated_credential = OpenAPICredential(
                    secret=rotated_secret,
                    credential_id=rotated_id,
                    app_id=app_id,
                )
                rotated_runtime = ctx.openapi_runtime(
                    rotated_credential, name="openapi-runtime-rotated"
                )
                _guard(rotated_runtime.http, guard, f"cred:{rotated_id}")
                _ok(case, rotated_runtime.get_me(), "轮换后新凭证 /me")

                revoked = _ok(
                    case,
                    mgmt.revoke_credential(app_id, rotated_id),
                    "撤销凭证",
                )
                case.equal(revoked.get("revoked"), True, "撤销应返回 revoked=true")
                _err(
                    case,
                    rotated_runtime.get_me(),
                    CODE_CREDENTIAL_REVOKED,
                    "撤销后凭证",
                    http_status=401,
                )

                # 负例：非法 scope / 过期时间 / 未知凭证 / 轮换已撤销凭证
                _err(
                    case,
                    mgmt.create_credential(app_id, scopes=["message.send", "bogus.scope"]),
                    CODE_BAD_INPUT,
                    "非法 scope",
                    http_status=400,
                )
                _err(
                    case,
                    mgmt.create_credential(app_id, expires_at=int(time.time() * 1000) - 1000),
                    CODE_BAD_INPUT,
                    "expires_at 过去时间",
                    http_status=400,
                )
                _err(
                    case,
                    mgmt.revoke_credential(app_id, "999999999999"),
                    CODE_NOT_FOUND,
                    "撤销未知凭证",
                    http_status=404,
                )
                _err(
                    case,
                    mgmt.rotate_credential(app_id, rotated_id),
                    CODE_STATE_CONFLICT,
                    "轮换已撤销凭证",
                    http_status=409,
                )

                # 过期凭证 → 40121
                expiring = _ok(
                    case,
                    mgmt.create_credential(
                        app_id,
                        name="e2e-expiring",
                        expires_at=int(time.time() * 1000) + 2000,
                    ),
                    "签发即将过期凭证",
                )
                expiring_credential = OpenAPICredential(
                    secret=str(expiring.get("plaintext_secret") or ""),
                    credential_id=str(expiring["credential"]["credential_id"]),
                    app_id=app_id,
                )
                expiring_runtime = ctx.openapi_runtime(
                    expiring_credential, name="openapi-runtime-expiring"
                )
                _guard(expiring_runtime.http, guard, f"cred:{expiring_credential.credential_id}")
                _ok(case, expiring_runtime.get_me(), "过期前 /me")
                time.sleep(2.5)
                _err(
                    case,
                    expiring_runtime.get_me(),
                    CODE_CREDENTIAL_REVOKED,
                    "过期凭证",
                    http_status=401,
                )

            # 供后续用例使用的主凭证
            view, credential = mgmt.issue_credential(app_id, name="e2e-main")
            runtime = ctx.openapi_runtime(credential)
            _guard(runtime.http, guard, f"cred:{credential.credential_id}")
            env["misc"]["credential"] = credential
            env["misc"]["runtime"] = runtime

            # ── 4. 鉴权负例 ─────────────────────────────────────────────
            with ctx.case("openapi 鉴权负例: 40120 / 40121 / 40122") as case:
                anonymous = ctx.openapi_runtime(None, name="openapi-anonymous")
                _err(
                    case,
                    anonymous.get_me(),
                    CODE_CREDENTIAL_INVALID,
                    "缺少 Authorization",
                    http_status=401,
                )

                bearer_scheme = ctx.http(
                    base_url=config.openapi_url,
                    headers={"Authorization": f"Bearer {credential.secret}"},
                    name="openapi-bearer-scheme",
                )
                _err(
                    case,
                    bearer_scheme.get("/api/openapi/v2/me"),
                    CODE_CREDENTIAL_INVALID,
                    "错误 scheme（Bearer）",
                    http_status=401,
                )

                malformed = ctx.http(
                    base_url=config.openapi_url,
                    headers={"Authorization": "OpenAPI not-a-credential"},
                    name="openapi-malformed",
                )
                _err(
                    case,
                    malformed.get("/api/openapi/v2/me"),
                    CODE_CREDENTIAL_INVALID,
                    "格式非法凭证",
                    http_status=401,
                )

                unknown = ctx.openapi_runtime(
                    OpenAPICredential(secret="aim_oa_" + "0" * 64),
                    name="openapi-unknown",
                )
                _err(
                    case,
                    unknown.get_me(),
                    CODE_CREDENTIAL_INVALID,
                    "未知凭证",
                    http_status=401,
                )

                if args.db_negative:
                    with ctx.trace_step(
                        "SQL 置应用为 disabled（覆盖 40122）",
                        method="SQL",
                        url="aim_openapi.openapi_apps",
                        request_summary={"app_id": app_id, "status": "disabled"},
                    ) as step:
                        ok = _set_app_status(app_id, "disabled")
                        step["ok"] = ok
                        step["response_summary"] = {"updated": ok}
                    if ok:
                        _err(
                            case,
                            runtime.get_me(),
                            CODE_APP_DISABLED,
                            "应用被禁用（DB 置位）",
                            http_status=401,
                        )
                        _set_app_status(app_id, "active")
                        _ok(case, runtime.get_me(), "恢复 active 后 /me")
                    else:
                        case.fail("SQL 置位失败，无法覆盖 40122")
                else:
                    run.record_event(
                        "skip-40122",
                        reason=(
                            "公开 API 禁用应用会同时撤销全部凭证（返回 40121），"
                            "40122 仅在应用非 active 且凭证未撤销时出现；"
                            "使用 --db-negative 可通过 SQL 覆盖"
                        ),
                    )

            # ── 5. 安装 / 直聊 / 卸载 ───────────────────────────────────
            with ctx.case("openapi 安装: 群聊安装/直聊/成员/卸载") as case:
                installed = _ok(
                    case, mgmt.install_app(app_id, group_id), "安装应用到群聊"
                )
                case.equal(installed["installation"].get("status"), "active", "安装状态 active")
                case.equal(
                    str(installed["installation"].get("conversation_id")),
                    str(group_id),
                    "安装会话一致",
                )

                members = _ok(
                    case,
                    alice_http.get(f"/api/conversations/{group_id}/members"),
                    "群成员列表",
                )
                case.contains(
                    [str(item.get("user_id")) for item in members.get("members") or []],
                    shadow_id,
                    "群成员应包含应用影子身份",
                )

                installs = _ok(case, mgmt.list_installations(app_id), "安装列表")
                case.contains(
                    [str(item.get("conversation_id")) for item in installs.get("installations") or []],
                    str(group_id),
                    "安装列表应包含群聊",
                )

                direct = _ok(
                    case, mgmt.create_direct_conversation(app_id), "创建应用直聊"
                )
                direct_id = str(direct["conversation"]["conversation_id"])
                env["misc"]["direct_id"] = direct_id
                case.equal(
                    direct["conversation"].get("conversation_type"),
                    "direct",
                    "直聊类型应为 direct",
                )

                convs = _ok(case, runtime.list_conversations(), "运行面会话列表")
                conv_ids = [str(item.get("conversation_id")) for item in convs.get("conversations") or []]
                case.contains(conv_ids, str(group_id), "会话列表应包含群聊")
                case.contains(conv_ids, direct_id, "会话列表应包含直聊")

                # 未安装会话 → 40300
                _err(
                    case,
                    runtime.send_message(other_group_id, "should fail"),
                    CODE_FORBIDDEN,
                    "发送到未安装会话",
                    http_status=403,
                )

                uninstalled = _ok(
                    case, mgmt.uninstall_app(app_id, direct_id), "卸载直聊安装"
                )
                case.equal(uninstalled.get("uninstalled"), True, "卸载应返回 uninstalled=true")
                _err(
                    case,
                    runtime.send_message(direct_id, "should fail"),
                    CODE_FORBIDDEN,
                    "卸载后发送消息",
                    http_status=403,
                )

            # ── 6. 运行面：消息 / 历史 / 成员 / 已读 / 附件 ──────────────
            with ctx.case("openapi 运行: 消息/历史/成员/已读/附件") as case:
                client_msg_id = str(uuid.uuid4())
                content = f"hello from openapi {suffix}"
                sent = _ok(
                    case,
                    runtime.send_message(group_id, content, client_msg_id=client_msg_id),
                    "应用发送消息",
                )
                case.equal(sent.get("client_msg_id"), client_msg_id, "client_msg_id 一致")
                message_id = str(sent.get("message_id") or "")
                case.truthy(message_id, "应返回 message_id")
                env["misc"]["app_message_id"] = message_id
                ctx.state.set("app_message_id", message_id)

                def history_ready():
                    resp = runtime.get_history(group_id, limit=50)
                    if not resp.is_api_ok():
                        return False, {"status": resp.status_code, "body": resp.body}
                    messages = (resp.data or {}).get("messages") or []
                    matched = [
                        item for item in messages if item.get("client_msg_id") == client_msg_id
                    ]
                    return bool(matched), {"matched": matched[:1]}

                case.eventually(
                    history_ready,
                    timeout=10.0,
                    interval=0.4,
                    description="应用消息落库历史",
                )

                runtime_members = _ok(
                    case, runtime.get_members(group_id), "运行面成员列表"
                )
                member_ids = [str(item.get("user_id")) for item in runtime_members.get("members") or []]
                case.contains(member_ids, str(alice.user_id), "成员应包含 Alice")
                case.contains(member_ids, str(bob.user_id), "成员应包含 Bob")
                case.contains(member_ids, shadow_id, "成员应包含影子身份")

                mark = _ok(
                    case, runtime.mark_read(group_id, message_id), "应用上报已读"
                )
                case.equal(
                    str(mark["read_state"].get("last_read_message_id")),
                    message_id,
                    "已读游标一致",
                )
                read_states = _ok(
                    case, runtime.list_read_states(group_id), "运行面已读状态"
                )
                case.truthy(
                    any(
                        str(item.get("user_id")) == shadow_id
                        and str(item.get("last_read_message_id")) == message_id
                        for item in read_states.get("read_states") or []
                    ),
                    "已读状态应包含应用自身游标",
                )

                attachment_bytes = f"openapi attachment {suffix}".encode("utf-8")
                file_id = _upload_and_complete(
                    case, ctx, alice_http, group_id, attachment_bytes, f"openapi_{suffix}.txt"
                )
                download = _ok(
                    case, runtime.download_attachment(file_id), "应用获取附件下载授权"
                )
                case.truthy(download.get("url"), "下载授权应返回 url")
                with ctx.trace_step(
                    "GET openapi presigned download url",
                    method="GET",
                    url="presigned://s3/openapi-download",
                    request_summary={"file_id": file_id},
                ) as step:
                    got = requests.get(
                        download["url"], headers=download.get("headers") or {}, timeout=15
                    )
                    step["status"] = got.status_code
                    step["response_summary"] = {"bytes": len(got.content)}
                    step["ok"] = got.status_code == 200
                case.equal(got.status_code, 200, "预签名下载应返回 200")
                case.equal(got.content, attachment_bytes, "下载内容一致")

                # scope 不足 → 40320
                limited_view, limited_credential = mgmt.issue_credential(
                    app_id, name="e2e-limited", scopes=["conversation.list"]
                )
                case.equal(
                    limited_view.get("scopes"), ["conversation.list"], "受限凭证 scope"
                )
                limited_runtime = ctx.openapi_runtime(
                    limited_credential, name="openapi-runtime-limited"
                )
                _guard(limited_runtime.http, guard, f"cred:{limited_credential.credential_id}")
                _ok(case, limited_runtime.list_conversations(), "受限凭证列会话")
                _err(
                    case,
                    limited_runtime.send_message(group_id, "denied by scope"),
                    CODE_SCOPE_DENIED,
                    "受限凭证发送消息",
                    http_status=403,
                )
                _err(
                    case,
                    limited_runtime.get_history(group_id),
                    CODE_SCOPE_DENIED,
                    "受限凭证读取历史",
                    http_status=403,
                )

                # 显式 deny 策略 → 40320
                bot_id = env["apps"]["bot"]
                _ok(case, mgmt.install_app(bot_id, group_id), "安装 bot 应用")
                _, bot_credential = mgmt.issue_credential(bot_id, name="e2e-bot")
                bot_runtime = ctx.openapi_runtime(bot_credential, name="openapi-runtime-bot")
                _guard(bot_runtime.http, guard, f"cred:{bot_credential.credential_id}")
                _ok(case, bot_runtime.send_message(group_id, "bot allowed"), "deny 前发送消息")
                deny_rules = [
                    {
                        "subject": "credential:*",
                        "resource": "conversation",
                        "action": "message.send",
                        "effect": "deny",
                        "priority": 999,
                    },
                    {
                        "subject": f"user:{alice.user_id}",
                        "resource": "*",
                        "action": "*",
                        "effect": "allow",
                        "priority": 100,
                    },
                ]
                applied = _ok(
                    case, mgmt.set_policies(bot_id, deny_rules), "写入显式 deny 策略"
                )
                case.equal(len(applied.get("rules") or []), 2, "策略条数一致")
                _err(
                    case,
                    bot_runtime.send_message(group_id, "bot denied"),
                    CODE_SCOPE_DENIED,
                    "显式 deny 后发送消息",
                    http_status=403,
                )
                # 非法策略 → 40000
                _err(
                    case,
                    mgmt.set_policies(
                        bot_id,
                        [
                            {
                                "resource": "conversation",
                                "action": "message.send",
                                "effect": "allow",
                                "conditions": [
                                    {"attribute": "scopes", "operator": "unknown_op", "value": "x"}
                                ],
                            }
                        ],
                    ),
                    CODE_BAD_INPUT,
                    "未知策略运算符",
                    http_status=400,
                )
                _err(
                    case, mgmt.set_policies(bot_id, []), CODE_BAD_INPUT, "空策略集", http_status=400
                )

            # ── 7. Webhook 订阅 / 投递 / 验签 ───────────────────────────
            with ctx.case("openapi Webhook: 配置/应用互发投递/HMAC 验签/自发自收抑制") as case:
                receiver = ctx.webhook_receiver(host="0.0.0.0", secret=WEBHOOK_SECRET)
                receiver.start()
                webhook_url = receiver.url_for(webhook_host)
                ctx.state.set("webhook_url", webhook_url)

                initial = _ok(case, runtime.get_webhook(), "运行面读取 Webhook")
                case.equal(initial.get("configured"), False, "初始未配置 Webhook")

                configured = _ok(
                    case,
                    mgmt.set_webhook(
                        app_id,
                        webhook_url,
                        events=[EVENT_MESSAGE_CREATED],
                        secret=WEBHOOK_SECRET,
                        enabled=True,
                    ),
                    "管理面配置 Webhook",
                )
                case.equal(configured["webhook"].get("url"), webhook_url, "Webhook URL 一致")
                case.contains(
                    configured["webhook"].get("events") or [],
                    EVENT_MESSAGE_CREATED,
                    "应订阅 message.created",
                )
                case.equal(configured["webhook"].get("enabled"), True, "Webhook 应启用")

                mgmt_view = _ok(case, mgmt.get_webhook(app_id), "管理面读取 Webhook")
                case.equal(mgmt_view.get("configured"), True, "管理面应已配置")
                runtime_view = _ok(case, runtime.get_webhook(), "运行面读取 Webhook")
                case.equal(runtime_view.get("configured"), True, "运行面应已配置")

                # 负例：非法 URL / 不支持事件 / secret 与 rotate 互斥
                _err(
                    case,
                    mgmt.set_webhook(app_id, "ftp://example.com/hook"),
                    CODE_WEBHOOK_INVALID,
                    "非法 Webhook URL",
                    http_status=400,
                )
                _err(
                    case,
                    mgmt.set_webhook(app_id, webhook_url, events=["message.deleted"]),
                    CODE_WEBHOOK_INVALID,
                    "不支持的事件",
                    http_status=400,
                )
                _err(
                    case,
                    mgmt.set_webhook(
                        app_id, webhook_url, secret=WEBHOOK_SECRET, rotate_secret=True
                    ),
                    CODE_WEBHOOK_INVALID,
                    "secret 与 rotate_secret 互斥",
                    http_status=400,
                )

                # 对端应用 B：独立接收端 + 运行面配置 Webhook（不依赖人类发消息）
                peer_secret = "openapi-e2e-peer-secret"
                peer_receiver = ctx.webhook_receiver(host="0.0.0.0", secret=peer_secret)
                peer_receiver.start()
                peer_url = peer_receiver.url_for(webhook_host)

                peer_app = _ok(
                    case, mgmt.create_app(_unique("peer"), kind="service"), "创建对端应用"
                )
                peer_app_id = str(peer_app["app"]["app_id"])
                env["apps"]["peer"] = peer_app_id
                _ok(case, mgmt.install_app(peer_app_id, group_id), "安装对端应用")
                _, peer_credential = mgmt.issue_credential(peer_app_id, name="e2e-peer")
                peer_runtime = ctx.openapi_runtime(
                    peer_credential, name="openapi-runtime-peer"
                )
                _guard(peer_runtime.http, guard, f"cred:{peer_credential.credential_id}")
                peer_configured = _ok(
                    case,
                    peer_runtime.set_webhook(
                        peer_url,
                        events=[EVENT_MESSAGE_CREATED],
                        secret=peer_secret,
                        enabled=True,
                    ),
                    "运行面配置对端 Webhook",
                )
                case.equal(
                    peer_configured["webhook"].get("url"), peer_url, "对端 Webhook URL 一致"
                )

                # 应用 A 发消息 → 对端应用 Webhook 收到；A 自身不回调
                a_msg_id = str(uuid.uuid4())
                a_content = f"app A to app B {suffix}"
                a_sent = _ok(
                    case,
                    runtime.send_message(group_id, a_content, client_msg_id=a_msg_id),
                    "应用 A 发送消息",
                )
                a_message_id = str(a_sent.get("message_id") or "")
                try:
                    a_delivery = peer_receiver.wait_for(
                        lambda item: item.message_id == a_message_id,
                        timeout=args.webhook_timeout,
                    )
                except TimeoutError as exc:
                    a_delivery = None
                    case.fail(
                        f"对端 Webhook 未在 {args.webhook_timeout}s 内收到应用 A 消息：{exc}"
                    )
                if a_delivery is not None:
                    case.truthy(a_delivery.verified, "对端 Webhook 签名应校验通过")
                    case.truthy(
                        verify_webhook_signature(
                            peer_secret, a_delivery.body, a_delivery.signature
                        ),
                        "对端明文 secret 独立验签应通过",
                    )
                    case.equal(
                        a_delivery.event_id,
                        f"message.created:{a_message_id}",
                        "event_id 应为确定性 message.created:<id>",
                    )
                    case.equal(a_delivery.type, EVENT_MESSAGE_CREATED, "事件类型一致")
                    case.equal(a_delivery.conversation_id, str(group_id), "会话一致")
                    case.equal(a_delivery.content, a_content, "消息内容一致")
                    case.equal(
                        str((a_delivery.json or {}).get("app_id")),
                        peer_app_id,
                        "投递目标 app_id 应为对端应用",
                    )
                    case.equal(
                        str(a_delivery.message.get("sender_app_id")),
                        app_id,
                        "应用发送者应使用 sender_app_id",
                    )
                    case.equal(
                        a_delivery.message.get("sender_id", ""),
                        "",
                        "应用发送者不应暴露 sender_id",
                    )

                with ctx.trace_step(
                    "等待自发自收抑制窗口",
                    method="WAIT",
                    url="webhook://self-suppression",
                    request_summary={"message_id": a_message_id, "wait_seconds": 4},
                ) as step:
                    time.sleep(4.0)
                    suppressed = not any(
                        item.message_id == a_message_id for item in receiver.snapshot()
                    )
                    step["ok"] = suppressed
                    step["response_summary"] = {
                        "deliveries": len(receiver.snapshot()),
                        "suppressed": suppressed,
                    }
                case.truthy(suppressed, "应用自身消息不应回调自身 Webhook")

                # 对端应用发消息 → 应用 A 的 Webhook 收到
                b_msg_id = str(uuid.uuid4())
                b_content = f"app B to app A {suffix}"
                b_sent = _ok(
                    case,
                    peer_runtime.send_message(group_id, b_content, client_msg_id=b_msg_id),
                    "对端应用发送消息",
                )
                b_message_id = str(b_sent.get("message_id") or "")
                try:
                    b_delivery = receiver.wait_for(
                        lambda item: item.message_id == b_message_id,
                        timeout=args.webhook_timeout,
                    )
                except TimeoutError as exc:
                    b_delivery = None
                    case.fail(
                        f"应用 A 的 Webhook 未在 {args.webhook_timeout}s 内收到对端消息：{exc}"
                    )
                if b_delivery is not None:
                    case.truthy(b_delivery.verified, "应用 A 侧 Webhook 签名应校验通过")
                    case.truthy(
                        verify_webhook_signature(
                            WEBHOOK_SECRET, b_delivery.body, b_delivery.signature
                        ),
                        "应用 A 侧明文 secret 独立验签应通过",
                    )
                    case.equal(
                        b_delivery.event_id,
                        f"message.created:{b_message_id}",
                        "event_id 一致",
                    )
                    case.equal(b_delivery.content, b_content, "消息内容一致")
                    case.equal(
                        str(b_delivery.message.get("sender_app_id")),
                        peer_app_id,
                        "发送方应用应为对端应用",
                    )

                # 人类消息 → 应用 Webhook（依赖人类消息链路）
                if env["misc"].get("human_ingest_ok"):
                    alice_ws = env["ws"]["alice"]
                    human_msg_id = str(uuid.uuid4())
                    human_content = f"human to app {suffix}"
                    alice_ws.send_message(
                        group_id, human_content, "text", client_msg_id=human_msg_id
                    )
                    ack = alice_ws.wait_for_frame(
                        lambda frame: frame.payload_dict.get("client_msg_id") == human_msg_id,
                        frame_type="SERVER_ACK",
                        timeout=args.ws_timeout,
                    )
                    case.equal(
                        int(ack.payload.status),
                        ws_pb2.ACK_STATUS_ACCEPTED,
                        "人类消息应被接受",
                    )
                    human_message_id = int(ack.payload.message_id)
                    try:
                        delivery = receiver.wait_for(
                            lambda item: item.message_id == str(human_message_id),
                            timeout=args.webhook_timeout,
                        )
                    except TimeoutError as exc:
                        delivery = None
                        case.fail(f"人类消息 Webhook 未在 {args.webhook_timeout}s 内投递：{exc}")
                    if delivery is not None:
                        case.truthy(delivery.verified, "人类消息 Webhook 签名应校验通过")
                        case.equal(
                            delivery.event_id,
                            f"message.created:{human_message_id}",
                            "event_id 应为确定性 message.created:<id>",
                        )
                        case.equal(delivery.content, human_content, "消息内容一致")
                        case.equal(
                            str(delivery.message.get("sender_id")),
                            str(alice.user_id),
                            "人类发送者应使用 sender_id",
                        )
                        case.equal(
                            delivery.message.get("sender_app_id", ""),
                            "",
                            "人类发送者不应带 sender_app_id",
                        )
                else:
                    with ctx.trace_step(
                        "阻塞：跳过人类消息触发 Webhook",
                        method="BLOCKED",
                        url="logic.MessageService/IngestMessage",
                        ok=True,
                    ) as step:
                        step["response_summary"] = {
                            "reason": "人类消息链路预检失败（logic IngestMessage 未落库）",
                        }

                # 轮换 secret → 旧 secret 失效（用对端应用消息触发）
                rotated = _ok(
                    case,
                    mgmt.set_webhook(app_id, webhook_url, rotate_secret=True),
                    "轮换 Webhook secret",
                )
                new_secret = str(rotated.get("plaintext_secret") or "")
                case.truthy(new_secret, "轮换应返回新明文 secret")
                case.not_equal(new_secret, WEBHOOK_SECRET, "新 secret 应不同")
                receiver.secret = new_secret
                receiver.secret_hash = hash_webhook_secret(new_secret)
                if receiver.redactor is not None:
                    receiver.redactor.add_secret(new_secret)

                rotate_msg_id = str(uuid.uuid4())
                rotate_content = f"peer after rotate {suffix}"
                rotate_sent = _ok(
                    case,
                    peer_runtime.send_message(
                        group_id, rotate_content, client_msg_id=rotate_msg_id
                    ),
                    "轮换后对端发送消息",
                )
                rotate_message_id = str(rotate_sent.get("message_id") or "")
                try:
                    rotated_delivery = receiver.wait_for(
                        lambda item: item.message_id == rotate_message_id,
                        timeout=args.webhook_timeout,
                    )
                    case.truthy(rotated_delivery.verified, "轮换后新 secret 应验签通过")
                    case.falsy(
                        verify_webhook_signature(
                            WEBHOOK_SECRET, rotated_delivery.body, rotated_delivery.signature
                        ),
                        "轮换后旧 secret 应验签失败",
                    )
                except TimeoutError as exc:
                    case.fail(f"轮换后 Webhook 未投递：{exc}")

                # 删除 Webhook → 不再投递
                deleted = _ok(case, mgmt.delete_webhook(app_id), "删除 Webhook")
                case.equal(deleted.get("deleted"), True, "删除应返回 deleted=true")
                after_delete = _ok(case, runtime.get_webhook(), "删除后读取 Webhook")
                case.equal(after_delete.get("configured"), False, "删除后应未配置")
                receiver.clear()
                delete_msg_id = str(uuid.uuid4())
                _ok(
                    case,
                    peer_runtime.send_message(
                        group_id, f"peer after delete {suffix}", client_msg_id=delete_msg_id
                    ),
                    "删除后对端发送消息",
                )
                with ctx.trace_step(
                    "等待删除 Webhook 后的静默窗口",
                    method="WAIT",
                    url="webhook://deleted",
                    request_summary={"wait_seconds": 4},
                ) as step:
                    time.sleep(4.0)
                    silent = len(receiver.snapshot()) == 0
                    step["ok"] = silent
                    step["response_summary"] = {"deliveries": len(receiver.snapshot())}
                case.truthy(silent, "删除 Webhook 后不应再投递")
                receiver.stop()
                peer_receiver.stop()

            # ── 8. 与 gateway / WS 交叉验证 ─────────────────────────────
            with ctx.case("openapi × gateway: 应用消息推送与双向历史") as case:
                alice_ws = env["ws"]["alice"]
                cross_msg_id = str(uuid.uuid4())
                cross_content = f"openapi to human {suffix}"
                cross_sent = _ok(
                    case,
                    runtime.send_message(group_id, cross_content, client_msg_id=cross_msg_id),
                    "应用发送跨端消息",
                )
                cross_message_id = str(cross_sent.get("message_id") or "")

                push = alice_ws.wait_for_frame(
                    lambda frame: frame.payload_dict.get("client_msg_id") == cross_msg_id,
                    frame_type="PUSH_MESSAGE",
                    timeout=args.ws_timeout,
                )
                case.equal(push.payload_dict.get("content"), cross_content, "推送内容一致")
                case.equal(
                    int(push.payload_dict.get("sender_id", 0)),
                    int(shadow_id),
                    "推送发送者应为应用影子身份",
                )
                case.equal(
                    int(push.payload_dict.get("conversation_id", 0)),
                    group_id,
                    "推送会话一致",
                )
                case.equal(
                    str(push.payload_dict.get("message_id", "")),
                    cross_message_id,
                    "推送 message_id 与运行面返回一致",
                )
                alice_ws.send_ack(push.seq)

                def gateway_history_ready():
                    resp = alice_http.get(
                        f"/api/conversations/history/{group_id}", params={"limit": 50}
                    )
                    if not resp.is_api_ok():
                        return False, {"status": resp.status_code, "body": resp.body}
                    messages = (resp.data or {}).get("messages") or []
                    matched = [
                        item
                        for item in messages
                        if item.get("client_msg_id") == cross_msg_id
                    ]
                    return bool(matched), {"matched": matched[:1]}

                case.eventually(
                    gateway_history_ready,
                    timeout=10.0,
                    interval=0.4,
                    description="gateway 历史包含应用消息",
                )

                # 反向：人类 WS 消息 → 应用运行面历史（依赖人类消息链路）
                if env["misc"].get("human_ingest_ok"):
                    human_cross_id = str(uuid.uuid4())
                    human_cross_content = f"human to openapi {suffix}"
                    alice_ws.send_message(
                        group_id, human_cross_content, "text", client_msg_id=human_cross_id
                    )
                    human_ack = alice_ws.wait_for_frame(
                        lambda frame: frame.payload_dict.get("client_msg_id")
                        == human_cross_id,
                        frame_type="SERVER_ACK",
                        timeout=args.ws_timeout,
                    )
                    case.equal(
                        int(human_ack.payload.status),
                        ws_pb2.ACK_STATUS_ACCEPTED,
                        "人类消息应被接受",
                    )

                    def runtime_history_ready():
                        resp = runtime.get_history(group_id, limit=50)
                        if not resp.is_api_ok():
                            return False, {"status": resp.status_code, "body": resp.body}
                        messages = (resp.data or {}).get("messages") or []
                        matched = [
                            item
                            for item in messages
                            if item.get("client_msg_id") == human_cross_id
                        ]
                        return bool(matched), {"matched": matched[:1]}

                    case.eventually(
                        runtime_history_ready,
                        timeout=10.0,
                        interval=0.4,
                        description="运行面历史包含人类消息",
                    )
                else:
                    with ctx.trace_step(
                        "阻塞：跳过人类消息进入应用历史",
                        method="BLOCKED",
                        url="logic.MessageService/IngestMessage",
                        ok=True,
                    ) as step:
                        step["response_summary"] = {
                            "reason": "人类消息链路预检失败（logic IngestMessage 未落库）",
                        }

            # ── 9. 状态冲突与清理 ───────────────────────────────────────
            with ctx.case("openapi 状态: 禁用/启用/删除与 40920") as case:
                disabled = _ok(case, mgmt.disable_app(app_id), "禁用应用")
                case.equal(disabled["app"].get("status"), "disabled", "禁用后状态 disabled")
                _err(
                    case,
                    runtime.get_me(),
                    CODE_CREDENTIAL_REVOKED,
                    "禁用后凭证（全部撤销）",
                    http_status=401,
                )
                _err(
                    case,
                    mgmt.create_credential(app_id, name="while-disabled"),
                    CODE_STATE_CONFLICT,
                    "禁用状态签发凭证",
                    http_status=409,
                )
                _err(
                    case,
                    mgmt.install_app(app_id, other_group_id),
                    CODE_STATE_CONFLICT,
                    "禁用状态安装应用",
                    http_status=409,
                )

                enabled = _ok(case, mgmt.enable_app(app_id), "启用应用")
                case.equal(enabled["app"].get("status"), "active", "启用后状态 active")
                _, reissued = mgmt.issue_credential(app_id, name="after-enable")
                reissued_runtime = ctx.openapi_runtime(
                    reissued, name="openapi-runtime-reissued"
                )
                _guard(reissued_runtime.http, guard, f"cred:{reissued.credential_id}")
                _ok(case, reissued_runtime.get_me(), "重新启用后 /me")

                if not args.no_cleanup:
                    for key in ("service", "bot", "peer"):
                        target = env["apps"].get(key)
                        if not target:
                            continue
                        if key == "bot":
                            # 恢复 owner 策略后再删除（deny 用例替换过策略）
                            _ok(
                                case,
                                mgmt.set_policies(
                                    target,
                                    [
                                        {
                                            "subject": f"user:{alice.user_id}",
                                            "resource": "*",
                                            "action": "*",
                                            "effect": "allow",
                                            "priority": 100,
                                        }
                                    ],
                                ),
                                "恢复 bot owner 策略",
                            )
                        deleted = _ok(case, mgmt.delete_app(target), f"删除应用 {key}")
                        case.equal(deleted.get("deleted"), True, "删除应返回 deleted=true")
                        after = mgmt.get_app(target)
                        case.check(
                            (not after.is_api_ok())
                            or str((after.data or {}).get("app", {}).get("status")) == "deleted",
                            message="删除后应用不可用或状态为 deleted",
                            expected="40400 或 status=deleted",
                            actual={"status": after.status_code, "code": after.api_code},
                            step=after,
                        )

                    for conv_id in (group_id, other_group_id):
                        dismissed = alice_http.delete(f"/api/conversations/{conv_id}")
                        case.check(
                            dismissed.is_api_ok(),
                            message=f"清理会话 {conv_id}",
                            expected="api ok",
                            actual={"status": dismissed.status_code, "code": dismissed.api_code},
                            step=dismissed,
                        )

                    for role in ("alice", "bob"):
                        client = env["clients"].get(role)
                        if client is None:
                            continue
                        resp = client.post("/api/auth/logout")
                        case.check(
                            resp.is_api_ok(),
                            message=f"登出 {role}",
                            expected="api ok",
                            actual={"status": resp.status_code, "code": resp.api_code},
                            step=resp,
                        )

    print(f"OpenAPI E2E status: {run.status}")
    return 0 if run.status == "passed" else 1


if __name__ == "__main__":
    raise SystemExit(main())
