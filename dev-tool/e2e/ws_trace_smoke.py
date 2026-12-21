#!/usr/bin/env python3
"""端到端验证 WS 发送→推送→ACK/已读回执的链路关联（含 Tempo 查询）。"""

from __future__ import annotations

import argparse
import os
import sys
import time
import uuid

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from testsdk import (  # noqa: E402
    SDKConfig,
    TempoTimeoutError,
    TestContext,
    TestRun,
    tempo_span_names,
)


def _has_required_spans(
    spans,
    *,
    message_id: int,
    push_seq: int,
    client_msg_id: str,
    send_trace_id: str,
) -> bool:
    names = set(tempo_span_names(spans))
    if (
        not {"ws.handle_send_message", "ws.write_frame", "ws.handle_client_ack"}
        <= names
    ):
        return False
    if any(span.trace_id and span.trace_id != send_trace_id for span in spans):
        return False
    send_ok = any(
        span.name == "ws.handle_send_message"
        and span.attr("ws.client_msg_id") == client_msg_id
        and str(span.attr("ws.message_id")) == str(message_id)
        for span in spans
    )
    write_ok = any(
        span.name == "ws.write_frame"
        and str(span.attr("ws.frame_seq")) == str(push_seq)
        and str(span.attr("ws.message_id")) == str(message_id)
        for span in spans
    )
    ack_ok = any(
        span.name == "ws.handle_client_ack"
        and str(span.attr("ws.ack_seq")) == str(push_seq)
        and (
            not span.attr("ws.ref_trace_id")
            or span.attr("ws.ref_trace_id") == send_trace_id
        )
        for span in spans
    )
    return send_ok and write_ok and ack_ok


def _register_and_login(http, email: str, username: str, password: str) -> str:
    response = http.post(
        "/api/auth/register",
        json={
            "email": email,
            "password": password,
            "username": username,
            "device_id": str(uuid.uuid4()),
        },
    )
    if not response.is_api_ok():
        raise RuntimeError(f"register failed: {response.status_code} {response.body}")
    device_id = str(uuid.uuid4())
    login = http.post(
        "/api/auth/login",
        json={"email": email, "password": password, "device_id": device_id},
    )
    if not login.is_api_ok():
        raise RuntimeError(f"login failed: {login.status_code} {login.body}")
    return login.data["access_token"]


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--wait-users", type=float, default=5.0)
    parser.add_argument("--ws-timeout", type=float, default=10.0)
    parser.add_argument("--tempo-timeout", type=float, default=15.0)
    parser.add_argument("--no-tempo", action="store_true")
    args = parser.parse_args()

    config = SDKConfig.from_env()
    suffix = uuid.uuid4().hex[:8]
    password = "Password123"
    alice_email = f"trace-a-{suffix}@aim.dev"
    bob_email = f"trace-b-{suffix}@aim.dev"
    client_msg_id = f"trace-{suffix}"

    with TestRun(name="ws-trace-smoke", config=config) as run:
        with TestContext(run) as ctx:
            http = ctx.http()
            with ctx.case("setup users and conversation") as case:
                alice_token = _register_and_login(
                    http, alice_email, f"trace_a_{suffix}", password
                )
                bob_token = _register_and_login(
                    http, bob_email, f"trace_b_{suffix}", password
                )
                time.sleep(args.wait_users)
                alice_http = ctx.http(token=alice_token)
                bob_http = ctx.http(token=bob_token)
                alice_users = alice_http.get(f"/api/users/by-name/trace_a_{suffix}")
                case.api_ok(alice_users)
                bob_users = bob_http.get(f"/api/users/by-name/trace_b_{suffix}")
                case.api_ok(bob_users)
                alice_id = alice_users.data["users"][0]["id"]
                bob_id = bob_users.data["users"][0]["id"]

                conversation = alice_http.post(
                    "/api/conversations",
                    json={"conversation_type": "direct", "member_ids": [bob_id]},
                )
                case.api_ok(conversation)
                conversation_id = conversation.data["conversation_id"]

                alice_ws = ctx.ws(token=alice_token, timeout=args.ws_timeout)
                bob_ws = ctx.ws(token=bob_token, timeout=args.ws_timeout)
                alice_ws.connect()
                bob_ws.connect()
                case.truthy(alice_ws.is_connected(), "alice ws connected")
                case.truthy(bob_ws.is_connected(), "bob ws connected")
                ctx.state.update(
                    {
                        "conversation_id": conversation_id,
                        "alice_id": alice_id,
                        "bob_id": bob_id,
                    }
                )

            with ctx.case("send message trace and push origin") as case:
                conversation_id = ctx.state.get("conversation_id")
                alice_ws.send_message(
                    conversation_id,
                    "hello ws trace",
                    client_msg_id=client_msg_id,
                )
                send_record = run.recorder.records[-1]
                send_trace_id = send_record["trace_id"]
                case.equal(send_record["method"], "WS_SEND")
                case.not_equal(send_trace_id, None)
                case.equal(send_trace_id, ctx.trace_context.trace_id)

                push = bob_ws.wait_for_frame(
                    lambda item: (
                        item.payload_dict.get("client_msg_id") == client_msg_id
                    ),
                    timeout=args.ws_timeout,
                )
                case.equal(push.trace_id, send_trace_id)
                case.equal(push.origin_trace_id, send_trace_id)
                message_id = push.payload_dict.get("message_id")
                case.not_equal(message_id, None)
                ctx.state.update(
                    {
                        "send_trace_id": send_trace_id,
                        "push_seq": push.seq,
                        "message_id": message_id,
                    }
                )

            with ctx.case("ack and read receipt reference send trace") as case:
                send_trace_id = ctx.state.get("send_trace_id")
                push_seq = ctx.state.get("push_seq")
                message_id = ctx.state.get("message_id")
                conversation_id = ctx.state.get("conversation_id")
                case.not_equal(ctx.trace_context.trace_id, send_trace_id)

                bob_ws.send_ack(push_seq)
                ack_record = run.recorder.records[-1]
                case.equal(ack_record["method"], "WS_SEND")
                case.equal(ack_record["trace_id"], send_trace_id)
                case.not_equal(ack_record["trace_id"], ctx.trace_context.trace_id)

                bob_ws.send_read_receipt(conversation_id, message_id)
                receipt_record = run.recorder.records[-1]
                case.equal(receipt_record["method"], "WS_SEND")
                case.equal(receipt_record["trace_id"], send_trace_id)

            if not args.no_tempo:
                with ctx.case("tempo trace chain") as case:
                    send_trace_id = ctx.state.get("send_trace_id")
                    message_id = ctx.state.get("message_id")
                    push_seq = ctx.state.get("push_seq")
                    if not send_trace_id or message_id is None or push_seq is None:
                        case.fail(
                            "前置发送/推送步骤未产出 trace_id 或 message_id，跳过 Tempo 校验",
                            evidence={
                                "send_trace_id": send_trace_id,
                                "message_id": message_id,
                                "push_seq": push_seq,
                            },
                        )
                    else:
                        try:
                            spans = ctx.tempo(timeout=args.ws_timeout).wait_for_trace(
                                send_trace_id,
                                timeout=args.tempo_timeout,
                                predicate=lambda items: _has_required_spans(
                                    items,
                                    message_id=message_id,
                                    push_seq=push_seq,
                                    client_msg_id=client_msg_id,
                                    send_trace_id=send_trace_id,
                                ),
                            )
                        except TempoTimeoutError as exc:
                            spans = exc.spans
                            case.fail(
                                f"Tempo 未找到完整链路: {exc}",
                                evidence={
                                    "trace_id": send_trace_id,
                                    "spans": tempo_span_names(spans),
                                },
                            )
                        else:
                            case.truthy(
                                _has_required_spans(
                                    spans,
                                    message_id=message_id,
                                    push_seq=push_seq,
                                    client_msg_id=client_msg_id,
                                    send_trace_id=send_trace_id,
                                ),
                                "required spans and correlation attributes present",
                                evidence={
                                    "spans": [
                                        {
                                            "name": span.name,
                                            "attributes": span.attributes,
                                        }
                                        for span in spans
                                    ]
                                },
                            )

    return 0 if run.status == "passed" else 1


if __name__ == "__main__":
    raise SystemExit(main())
