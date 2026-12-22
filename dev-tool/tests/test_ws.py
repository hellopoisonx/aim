import json
import threading
import time
import unittest
from types import SimpleNamespace
from unittest import mock

import websocket

from pb import ws_pb2
from testsdk import (
    Redactor,
    StateTracker,
    TraceContext,
    TraceRecorder,
    WsClient,
    WsConnectionError,
    WsTimeoutError,
    decode_payload,
    frame_type_name,
    payload_to_dict,
)


class _FakeWs:
    def __init__(self):
        self.sent = []
        self.closed = False

    def send(self, data, opcode=None):
        self.sent.append(data)

    def close(self):
        self.closed = True


class _FakeWebSocketApp:
    instances = []
    on_open_hook = None

    def __init__(
        self,
        url,
        header=None,
        on_open=None,
        on_message=None,
        on_error=None,
        on_close=None,
        subprotocols=None,
    ):
        self.url = url
        self.header = header
        self.on_open = on_open
        self.on_message = on_message
        self.on_error = on_error
        self.on_close = on_close
        self.subprotocols = subprotocols
        self.closed = threading.Event()
        self.sock = None
        self.sent = []
        self.instances.append(self)

    def send(self, data, opcode=None):
        self.sent.append(data)

    def run_forever(self):
        self.on_open(self)
        if _FakeWebSocketApp.on_open_hook is not None:
            _FakeWebSocketApp.on_open_hook()
        self.closed.wait(timeout=2.0)

    def close(self):
        self.on_close(self, 1000, "bye")
        self.closed.set()


class _FailingWebSocketApp:
    def __init__(
        self,
        url,
        header=None,
        on_open=None,
        on_message=None,
        on_error=None,
        on_close=None,
        **kwargs,
    ):
        self.on_error = on_error
        self.on_close = on_close

    def run_forever(self):
        self.on_error(self, "connection refused")
        self.on_close(self, None, "refused")

    def close(self):
        return


def _connected_client(**kwargs):
    state = kwargs.pop("state", StateTracker())
    recorder = kwargs.pop("recorder", TraceRecorder(Redactor(), state))
    client = WsClient(
        url="ws://127.0.0.1:8888/ws",
        recorder=recorder,
        state=state,
        **kwargs,
    )
    fake = _FakeWs()
    client._ws = fake
    client._connected = True
    return client, fake, recorder, state


class WsTests(unittest.TestCase):
    def test_send_message_and_frames_are_traced_and_redacted(self):
        client, fake, recorder, _ = _connected_client(token="ws-secret-token")
        client_msg_id = client.send_message(
            123, "hello 13800138000", client_msg_id="cid-1", mentions=["5", "6"]
        )
        self.assertEqual(client_msg_id, "cid-1")
        self.assertEqual(len(fake.sent), 1)
        frame = ws_pb2.WsFrame()
        frame.ParseFromString(fake.sent[0])
        self.assertEqual(frame.type, ws_pb2.FRAME_TYPE_SEND_MESSAGE)
        self.assertEqual(frame.seq, 1)
        payload = ws_pb2.SendMessagePayload()
        payload.ParseFromString(frame.payload)
        self.assertEqual(payload.conversation_id, 123)
        self.assertEqual(payload.content, "hello 13800138000")
        self.assertEqual(payload.client_msg_id, "cid-1")
        self.assertEqual(list(payload.mentions), ["5", "6"])
        record = recorder.records[0]
        self.assertEqual(record["kind"], "ws")
        self.assertEqual(record["method"], "WS_SEND")
        self.assertEqual(
            record["request_summary"]["frame_type"], "FRAME_TYPE_SEND_MESSAGE"
        )
        self.assertEqual(record["request_summary"]["seq"], 1)
        self.assertIsNone(record["status"])
        self.assertEqual(record["state_diff"], {})
        dumped = json.dumps(record, ensure_ascii=False)
        self.assertNotIn("13800138000", dumped)
        self.assertIn("<REDACTED>", dumped)

        seq2 = client.send_heartbeat(last_seq=9)
        self.assertEqual(seq2, 2)
        seq3 = client.send_typing(123)
        self.assertEqual(seq3, 3)
        seq4 = client.send_read_receipt(123, 44)
        self.assertEqual(seq4, 4)
        seq5 = client.send_ack(8)
        self.assertEqual(seq5, 5)
        seq6 = client.send_focus_conversation(123)
        self.assertEqual(seq6, 6)
        self.assertEqual(
            [
                record["request_summary"]["frame_type"]
                for record in recorder.records[1:]
            ],
            [
                "FRAME_TYPE_HEARTBEAT",
                "FRAME_TYPE_TYPING",
                "FRAME_TYPE_READ_RECEIPT",
                "FRAME_TYPE_ACK",
                "FRAME_TYPE_FOCUS_CONVERSATION",
            ],
        )
        heartbeat_payload = ws_pb2.HeartbeatPayload()
        frame = ws_pb2.WsFrame()
        frame.ParseFromString(fake.sent[1])
        heartbeat_payload.ParseFromString(frame.payload)
        self.assertEqual(heartbeat_payload.last_seq, 9)

    def test_send_frame_not_connected_and_edge_payloads(self):
        client = WsClient(url="ws://x/ws", recorder=TraceRecorder())
        with self.assertRaises(WsConnectionError):
            client.send_message(1, "hi")
        client._ws = _FakeWs()
        client._connected = True
        self.assertEqual(client._serialize_payload(None), (b"", {}))
        self.assertEqual(client._serialize_payload(b"raw"), (b"raw", {"raw": "raw"}))
        with self.assertRaises(TypeError):
            client._serialize_payload(object())
        seq = client.send_frame(999)
        self.assertEqual(seq, 1)
        self.assertEqual(frame_type_name(999), "UNKNOWN(999)")

    def test_receive_decode_wait_and_trace(self):
        client, fake, recorder, _ = _connected_client()
        payload = ws_pb2.PushMessagePayload()
        payload.conversation_id = 10
        payload.content = "pushed 13800138000"
        payload.client_msg_id = "cid-9"
        frame = ws_pb2.WsFrame()
        frame.type = ws_pb2.FRAME_TYPE_PUSH_MESSAGE
        frame.seq = 5
        frame.payload = payload.SerializeToString()
        frame.trace_id = "a" * 32
        client._on_message(None, frame.SerializeToString())
        self.assertEqual(len(client.frames), 1)
        received = client.wait_for_frame(frame_type="PUSH_MESSAGE", timeout=0.2)
        self.assertEqual(received.seq, 5)
        self.assertEqual(received.trace_id, "a" * 32)
        self.assertEqual(received.payload.content, "pushed 13800138000")
        self.assertEqual(received.payload_dict["client_msg_id"], "cid-9")
        self.assertIsNotNone(received.step_id)
        with self.assertRaises(WsTimeoutError):
            client.wait_for_frame(frame_type="PUSH_MESSAGE", timeout=0.02)
        again = client.wait_for_frame(
            lambda item: item.payload_dict.get("client_msg_id") == "cid-9",
            timeout=0.05,
            consume=False,
        )
        self.assertEqual(again.seq, 5)
        record = recorder.records[-1]
        self.assertEqual(record["method"], "WS_RECV")
        self.assertEqual(
            record["response_summary"]["frame_type"], "FRAME_TYPE_PUSH_MESSAGE"
        )
        self.assertEqual(record["response_summary"]["seq"], 5)
        self.assertEqual(record["trace_id"], "a" * 32)
        dumped = json.dumps(record, ensure_ascii=False)
        self.assertNotIn("13800138000", dumped)
        self.assertIn("<REDACTED>", dumped)

        with self.assertRaises(WsTimeoutError):
            client.wait_for_frame(timeout=0.01)

        client._on_message(None, b"not-a-frame")
        parse_error = recorder.records[-1]
        self.assertEqual(parse_error["frame_type"], "PARSE_ERROR")
        self.assertFalse(parse_error["ok"])
        self.assertIsNotNone(parse_error["error"])

    def test_ack_and_read_receipt_reference_received_trace(self):
        client, fake, recorder, _ = _connected_client()
        push_trace = "b" * 32
        origin_trace = "c" * 32
        payload = ws_pb2.PushMessagePayload()
        payload.message_id = 777
        payload.conversation_id = 10
        payload.origin_trace_id = origin_trace
        frame = ws_pb2.WsFrame()
        frame.type = ws_pb2.FRAME_TYPE_PUSH_MESSAGE
        frame.seq = 5
        frame.trace_id = push_trace
        frame.payload = payload.SerializeToString()
        client._on_message(None, frame.SerializeToString())

        received = client.wait_for_frame(frame_type="PUSH_MESSAGE", timeout=0.2)
        self.assertEqual(received.trace_id, push_trace)
        self.assertEqual(received.origin_trace_id, origin_trace)

        client.send_ack(5)
        ack_frame = ws_pb2.WsFrame()
        ack_frame.ParseFromString(fake.sent[-1])
        self.assertEqual(ack_frame.type, ws_pb2.FRAME_TYPE_ACK)
        self.assertEqual(ack_frame.ref_trace_id, push_trace)
        self.assertEqual(recorder.records[-1]["trace_id"], push_trace)

        client.send_read_receipt(10, 777)
        receipt_frame = ws_pb2.WsFrame()
        receipt_frame.ParseFromString(fake.sent[-1])
        self.assertEqual(receipt_frame.type, ws_pb2.FRAME_TYPE_READ_RECEIPT)
        self.assertEqual(receipt_frame.ref_trace_id, origin_trace)
        self.assertEqual(recorder.records[-1]["trace_id"], origin_trace)

        # 未携带 origin_trace_id 的历史推送回退到帧 trace_id
        legacy_trace = "d" * 32
        legacy_payload = ws_pb2.PushMessagePayload()
        legacy_payload.message_id = 778
        legacy_payload.conversation_id = 10
        legacy = ws_pb2.WsFrame()
        legacy.type = ws_pb2.FRAME_TYPE_PUSH_MESSAGE
        legacy.seq = 6
        legacy.trace_id = legacy_trace
        legacy.payload = legacy_payload.SerializeToString()
        client._on_message(None, legacy.SerializeToString())
        legacy_received = client.wait_for_frame(lambda item: item.seq == 6, timeout=0.2)
        self.assertEqual(legacy_received.origin_trace_id, legacy_trace)
        client.send_read_receipt(10, 778)
        receipt_frame.ParseFromString(fake.sent[-1])
        self.assertEqual(receipt_frame.ref_trace_id, legacy_trace)

        # 未在映射内的 ack_seq 不写 ref_trace_id
        client.send_ack(999)
        ack_frame.ParseFromString(fake.sent[-1])
        self.assertEqual(ack_frame.ref_trace_id, "")

    def test_ref_trace_id_aligns_traceparent_and_summary(self):
        state = StateTracker()
        recorder = TraceRecorder(Redactor(), state)
        root = TraceContext.new_root()
        recorder.default_trace_context = root
        client, fake, _, _ = _connected_client(recorder=recorder, state=state)
        ref_trace_id = "e" * 32
        client.send_frame(ws_pb2.FRAME_TYPE_ACK, ref_trace_id=ref_trace_id)
        frame = ws_pb2.WsFrame()
        frame.ParseFromString(fake.sent[-1])
        self.assertEqual(frame.ref_trace_id, ref_trace_id)
        self.assertTrue(frame.traceparent.startswith(f"00-{ref_trace_id}-"))
        record = recorder.records[-1]
        self.assertEqual(record["trace_id"], ref_trace_id)
        self.assertEqual(record["request_summary"]["traceparent"], frame.traceparent)
        self.assertEqual(record["request_summary"]["ref_trace_id"], ref_trace_id)
        self.assertEqual(record["request_summary"]["trace_id"], "")

        invalid_ref = "not-a-trace-id"
        client.send_frame(ws_pb2.FRAME_TYPE_ACK, ref_trace_id=invalid_ref)
        frame.ParseFromString(fake.sent[-1])
        self.assertEqual(frame.ref_trace_id, invalid_ref)
        self.assertTrue(frame.traceparent.startswith(f"00-{root.trace_id}-"))
        record = recorder.records[-1]
        self.assertEqual(record["trace_id"], root.trace_id)
        self.assertEqual(record["request_summary"]["ref_trace_id"], invalid_ref)

        client.send_frame(ws_pb2.FRAME_TYPE_ACK, ref_trace_id=ref_trace_id)
        frame.ParseFromString(fake.sent[-1])
        self.assertTrue(frame.traceparent.startswith(f"00-{ref_trace_id}-"))

    def test_frame_batch_envelope_dispatches_inner_frames_in_order(self):
        """FRAME_TYPE_FRAME_BATCH 信封按原顺序逐条分发，信封 seq=0 不推进 pending。"""
        client, fake, recorder, _ = _connected_client()
        seen = []
        client.on_frame = lambda received: seen.append((received.frame_type, received.seq))

        def push(seq: int, content: str) -> ws_pb2.WsFrame:
            frame = ws_pb2.WsFrame()
            frame.type = ws_pb2.FRAME_TYPE_PUSH_MESSAGE
            frame.seq = seq
            frame.payload = ws_pb2.PushMessagePayload(
                message_id=seq, conversation_id=10, content=content
            ).SerializeToString()
            return frame

        envelope = ws_pb2.WsFrame()
        envelope.type = ws_pb2.FRAME_TYPE_FRAME_BATCH
        envelope.seq = 0
        envelope.payload = ws_pb2.FrameBatch(
            frames=[push(5, "a"), push(6, "b"), push(7, "c")]
        ).SerializeToString()

        client._on_message(None, envelope.SerializeToString())

        self.assertEqual(
            seen,
            [
                (ws_pb2.FRAME_TYPE_PUSH_MESSAGE, 5),
                (ws_pb2.FRAME_TYPE_PUSH_MESSAGE, 6),
                (ws_pb2.FRAME_TYPE_PUSH_MESSAGE, 7),
            ],
        )
        self.assertEqual(client.batch_count, 1)
        self.assertEqual(client.last_pending_seq(), 7, "inner frames advance the pending cursor")
        self.assertEqual([r.seq for r in client.frames], [5, 6, 7])
        self.assertEqual(
            [r["frame_type"] for r in recorder.records if r.get("direction") == "recv"],
            ["FRAME_TYPE_PUSH_MESSAGE"] * 3,
            "the envelope itself is not traced as a frame",
        )
        # 建连时声明 aim.batch 子协议：网关注册并帧能力后才会发送信封。
        _FakeWebSocketApp.instances = []
        _FakeWebSocketApp.on_open_hook = None
        with mock.patch.object(websocket, "WebSocketApp", _FakeWebSocketApp):
            handshake = WsClient(url="ws://127.0.0.1:8888/ws", token="t", timeout=1.0)
            _FakeWebSocketApp.on_open_hook = lambda: None
            handshake.connect()
            self.assertEqual(_FakeWebSocketApp.instances[0].subprotocols, ["aim.batch"])
            handshake.disconnect()

        # 单帧路径不变。
        client._on_message(None, push(8, "d").SerializeToString())
        self.assertEqual(client.batch_count, 1)
        self.assertEqual(client.last_pending_seq(), 8)

    def test_wait_for_frame_wakes_on_background_receive(self):
        client, _, _, _ = _connected_client()
        result = {}

        def waiter():
            try:
                result["frame"] = client.wait_for_frame(timeout=1.0)
            except Exception as exc:
                result["error"] = exc

        thread = threading.Thread(target=waiter)
        thread.start()
        time.sleep(0.05)
        payload = ws_pb2.PushTypingPayload()
        payload.user_id = 3
        frame = ws_pb2.WsFrame()
        frame.type = ws_pb2.FRAME_TYPE_PUSH_TYPING
        frame.seq = 1
        frame.payload = payload.SerializeToString()
        client._on_message(None, frame.SerializeToString())
        thread.join(timeout=2.0)
        self.assertNotIn("error", result)
        self.assertEqual(result["frame"].payload.user_id, 3)

    def test_connect_success_and_disconnect_trace(self):
        _FakeWebSocketApp.instances = []
        _FakeWebSocketApp.on_open_hook = None
        with mock.patch.object(websocket, "WebSocketApp", _FakeWebSocketApp):
            state = StateTracker()
            recorder = TraceRecorder(Redactor(), state)
            client = WsClient(
                url="ws://127.0.0.1:8888/ws?token=ws-query",
                recorder=recorder,
                state=state,
                token="ws-secret-token",
                headers={"X-Test": "1"},
                timeout=1.0,
            )
            _FakeWebSocketApp.on_open_hook = lambda: state.set("connected", True)
            client.connect()
            self.assertTrue(client.is_connected())
            self.assertEqual(len(_FakeWebSocketApp.instances), 1)
            app = _FakeWebSocketApp.instances[0]
            self.assertEqual(app.header["Authorization"], "Bearer ws-secret-token")
            self.assertEqual(app.header["X-Test"], "1")
            connect_record = recorder.records[0]
            self.assertEqual(connect_record["method"], "WS_CONNECT")
            self.assertEqual(connect_record["status"], 101)
            self.assertTrue(connect_record["ok"])
            self.assertEqual(connect_record["state_diff"]["added"], {"connected": True})
            dumped = json.dumps(connect_record, ensure_ascii=False)
            self.assertNotIn("ws-secret-token", dumped)
            self.assertNotIn("ws-query", dumped)
            self.assertIn("<REDACTED>", dumped)
            client.disconnect()
            self.assertFalse(client.is_connected())
            self.assertEqual(recorder.records[-1]["method"], "WS_DISCONNECT")
            client.disconnect()
            _FakeWebSocketApp.on_open_hook = None

    def test_connect_handshake_tracecontext(self):
        class _TracingFakeApp(_FakeWebSocketApp):
            def __init__(self, url, header=None, **kwargs):
                super().__init__(url, header=header, **kwargs)
                traceparent = (header or {}).get("traceparent", "")
                if traceparent:
                    parts = traceparent.split("-")
                    self.sock = SimpleNamespace(
                        headers={
                            "traceparent": f"00-{parts[1]}-{'1' * 16}-01",
                            "tracestate": "vendor=aim",
                        }
                    )

        _FakeWebSocketApp.instances = []
        _TracingFakeApp.instances = []
        with mock.patch.object(websocket, "WebSocketApp", _TracingFakeApp):
            recorder = TraceRecorder()
            root = TraceContext.new_root(tracestate="vendor=aim")
            recorder.default_trace_context = root
            client = WsClient(
                url="ws://127.0.0.1:8888/ws",
                recorder=recorder,
                timeout=1.0,
            )
            client.connect()
            app = client._ws
            sent_traceparent = app.header["traceparent"]
            self.assertTrue(sent_traceparent.startswith(f"00-{root.trace_id}-"))
            self.assertNotEqual(sent_traceparent.split("-")[2], root.span_id)
            self.assertEqual(app.header["tracestate"], "vendor=aim")
            connect_record = recorder.records[0]
            self.assertEqual(connect_record["trace_id"], root.trace_id)
            self.assertEqual(
                connect_record["request_summary"]["headers"]["traceparent"],
                sent_traceparent,
            )
            self.assertEqual(
                connect_record["response_summary"]["headers"]["traceparent"],
                f"00-{root.trace_id}-{'1' * 16}-01",
            )
            self.assertEqual(client.trace_id, root.trace_id)
            self.assertEqual(
                client.handshake_response_headers["tracestate"], "vendor=aim"
            )
            client.send_message(1, "hi")
            send_record = recorder.records[-1]
            self.assertEqual(send_record["trace_id"], root.trace_id)
            sent_frame = ws_pb2.WsFrame()
            sent_frame.ParseFromString(app.sent[-1])
            self.assertTrue(sent_frame.traceparent.startswith(f"00-{root.trace_id}-"))
            self.assertNotEqual(sent_frame.traceparent.split("-")[2], root.span_id)
            self.assertEqual(sent_frame.tracestate, "vendor=aim")
            client.disconnect()

        with mock.patch.object(websocket, "WebSocketApp", _FakeWebSocketApp):
            _FakeWebSocketApp.instances = []
            recorder = TraceRecorder()
            recorder.default_trace_context = TraceContext.new_root()
            client = WsClient(
                url="ws://127.0.0.1:8888/ws",
                recorder=recorder,
                timeout=1.0,
                propagate_trace=False,
            )
            client.connect()
            self.assertNotIn("traceparent", client._ws.header)
            self.assertIsNone(recorder.records[0]["trace_id"])
            client.send_message(1, "no trace")
            sent_frame = ws_pb2.WsFrame()
            sent_frame.ParseFromString(client._ws.sent[-1])
            self.assertEqual(sent_frame.traceparent, "")
            self.assertIsNone(recorder.records[-1]["trace_id"])
            client.disconnect()

    def test_connect_failure_traced(self):
        with mock.patch.object(websocket, "WebSocketApp", _FailingWebSocketApp):
            recorder = TraceRecorder()
            client = WsClient(
                url="ws://127.0.0.1:8888/ws",
                recorder=recorder,
                token="ws-secret",
                timeout=1.0,
            )
            with self.assertRaises(WsConnectionError):
                client.connect()
            record = recorder.records[-1]
            self.assertEqual(record["method"], "WS_CONNECT")
            self.assertIsNone(record["status"])
            self.assertFalse(record["ok"])
            self.assertIn("refused", record["error"])
            dumped = json.dumps(record, ensure_ascii=False)
            self.assertNotIn("ws-secret", dumped)

    def test_send_failure_and_connect_timeout(self):
        class _BoomWs:
            def send(self, data, opcode=None):
                raise OSError("send failed")

            def close(self):
                return

        recorder = TraceRecorder()
        client = WsClient(url="ws://x/ws", recorder=recorder)
        client._ws = _BoomWs()
        client._connected = True
        with self.assertRaises(WsConnectionError):
            client.send_message(1, "hi")
        record = recorder.records[-1]
        self.assertEqual(record["method"], "WS_SEND")
        self.assertFalse(record["ok"])
        self.assertIn("send failed", record["error"])

        class _SilentApp:
            def __init__(
                self,
                url,
                header=None,
                on_open=None,
                on_message=None,
                on_error=None,
                on_close=None,
                **kwargs,
            ):
                self.closed = threading.Event()

            def run_forever(self):
                self.closed.wait(timeout=0.5)

            def close(self):
                self.closed.set()

        with mock.patch.object(websocket, "WebSocketApp", _SilentApp):
            timeout_recorder = TraceRecorder()
            timeout_client = WsClient(
                url="ws://x/ws", recorder=timeout_recorder, timeout=0.05
            )
            with self.assertRaises(WsConnectionError):
                timeout_client.connect(timeout=0.05)
            connect_record = timeout_recorder.records[-1]
            self.assertEqual(connect_record["method"], "WS_CONNECT")
            self.assertFalse(connect_record["ok"])
            self.assertIn("timed out", connect_record["error"])

    def test_proto_helpers(self):
        payload = ws_pb2.SendMessagePayload()
        payload.content = "hi"
        frame = ws_pb2.WsFrame()
        frame.type = ws_pb2.FRAME_TYPE_SEND_MESSAGE
        frame.payload = payload.SerializeToString()
        decoded = decode_payload(frame)
        self.assertEqual(decoded.content, "hi")
        self.assertEqual(payload_to_dict(decoded), {"content": "hi"})
        self.assertEqual(payload_to_dict(None), {})
        self.assertEqual(payload_to_dict({"a": 1}), {"a": 1})
        self.assertEqual(payload_to_dict("raw"), {"raw": "raw"})
        empty = ws_pb2.WsFrame()
        empty.type = ws_pb2.FRAME_TYPE_SEND_MESSAGE
        self.assertIsNone(decode_payload(empty))
        unknown = ws_pb2.WsFrame()
        unknown.type = 999
        self.assertIsNone(decode_payload(unknown))
        self.assertEqual(
            frame_type_name(ws_pb2.FRAME_TYPE_HEARTBEAT), "FRAME_TYPE_HEARTBEAT"
        )


if __name__ == "__main__":
    unittest.main()
