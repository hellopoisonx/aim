import threading
import time
import unittest
from unittest import mock

import websocket

from pb import ws_pb2
from testsdk import TraceRecorder, WsClient, WsConnectionError


class _FakeWs:
    def __init__(self):
        self.sent = []
        self.closed = False

    def send(self, data, opcode=None):
        self.sent.append(data)

    def close(self):
        self.closed = True


class _App:
    instances = []
    fail_first = False

    def __init__(self, url, header=None, **kwargs):
        self.url = url
        self.header = header or {}
        self.kwargs = kwargs
        self.sock = None
        self.sent = []
        self.closed = threading.Event()
        self.instances.append(self)

    def run_forever(self):
        if _App.fail_first and len(_App.instances) == 1:
            self.kwargs["on_error"](self, "refused")
            self.kwargs["on_close"](self, None, "refused")
            return
        self.kwargs["on_open"](self)
        self.closed.wait(timeout=2.0)

    def send(self, data, opcode=None):
        self.sent.append(data)

    def close(self):
        self.kwargs["on_close"](self, 1000, "bye")
        self.closed.set()


class WsBenchModeTests(unittest.TestCase):
    def test_lightweight_mode_skips_tracing_and_retains_no_frames(self):
        recorder = TraceRecorder()
        client = WsClient(
            url="ws://x/ws",
            recorder=recorder,
            token="secret-token",
            capture=False,
            retain_frames=False,
            propagate_trace=True,
        )
        fake = _FakeWs()
        client._ws = fake
        client._connected = True
        self.assertEqual(client.send_message(1, "hi", client_msg_id="cid-1"), "cid-1")
        frame = ws_pb2.WsFrame()
        frame.ParseFromString(fake.sent[-1])
        self.assertEqual(frame.traceparent, "")
        self.assertEqual(recorder.records, [])

        payload = ws_pb2.PushMessagePayload()
        payload.client_msg_id = "cid-1"
        payload.message_id = 5
        incoming = ws_pb2.WsFrame()
        incoming.type = ws_pb2.FRAME_TYPE_PUSH_MESSAGE
        incoming.seq = 42
        incoming.trace_id = "a" * 32
        incoming.payload = payload.SerializeToString()
        seen = []
        client.on_frame = seen.append
        client._on_message(None, incoming.SerializeToString())
        self.assertEqual(len(seen), 1)
        self.assertEqual(seen[0].payload.client_msg_id, "cid-1")
        self.assertEqual(client.frames, [])
        self.assertEqual(client.last_pending_seq(), 42)
        self.assertEqual(recorder.records, [])

        client.send_heartbeat()
        frame = ws_pb2.WsFrame()
        frame.ParseFromString(fake.sent[-1])
        heartbeat = ws_pb2.HeartbeatPayload()
        heartbeat.ParseFromString(frame.payload)
        self.assertEqual(heartbeat.last_seq, 42)
        self.assertEqual(client.last_pending_seq(), 42)

        client.send_ack(50)
        self.assertEqual(client.last_pending_seq(), 50)
        client._on_message(None, b"bad")
        self.assertEqual(recorder.records, [])

    def test_lightweight_connect_and_heartbeat_and_reconnect(self):
        _App.instances = []
        _App.fail_first = True
        with mock.patch.object(websocket, "WebSocketApp", _App):
            client = WsClient(
                url="ws://x/ws",
                token="t",
                capture=False,
                timeout=0.5,
                heartbeat_interval=0.02,
                reconnect_max_retries=2,
                reconnect_backoff=0.01,
            )
            self.assertTrue(client.reconnect())
            self.assertTrue(client.is_connected())
            app = _App.instances[-1]
            self.assertNotIn("traceparent", app.header)
            time.sleep(0.06)
            self.assertTrue(app.sent)
            self.assertEqual(client.recorder.records, [])
            client.disconnect()
            self.assertFalse(client.is_connected())
        _App.fail_first = False

        with mock.patch.object(websocket, "WebSocketApp", _App):
            _App.instances = []
            client2 = WsClient(url="ws://x/ws", timeout=0.5, capture=True)
            client2.connect()
            self.assertTrue(client2.ensure_connected())
            self.assertTrue(client2.frames == [])
            client2.disconnect()
            self.assertFalse(client2.ensure_connected(max_retries=0))

    def test_lightweight_send_failure(self):
        class _Boom:
            def send(self, data, opcode=None):
                raise OSError("boom")

            def close(self):
                return

        client = WsClient(url="ws://x/ws", capture=False)
        client._ws = _Boom()
        client._connected = True
        with self.assertRaises(WsConnectionError):
            client.send_message(1, "x")


if __name__ == "__main__":
    unittest.main()
