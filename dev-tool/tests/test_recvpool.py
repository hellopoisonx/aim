import unittest

from pb import ws_pb2
from testsdk import WsClient
from testsdk.recvpool import auto_worker_count, split_items


class RecvPoolHelpersTests(unittest.TestCase):
    def test_split_items_round_robin_and_drop_empty(self):
        items = list(range(10))
        buckets = split_items(items, 4)
        self.assertEqual(len(buckets), 4)
        self.assertEqual(sorted(sum(buckets, [])), items)
        self.assertEqual([len(b) for b in buckets], [3, 3, 2, 2])
        self.assertEqual(split_items([], 4), [])
        self.assertEqual(split_items([1], 0), [[1]])

    def test_auto_worker_count(self):
        self.assertEqual(auto_worker_count(0), 0)
        self.assertEqual(auto_worker_count(10), 1)
        self.assertEqual(auto_worker_count(19), 1)
        self.assertEqual(auto_worker_count(20), 2)
        self.assertEqual(auto_worker_count(50), 2)
        self.assertEqual(auto_worker_count(51), 2)
        self.assertEqual(auto_worker_count(184), 4)
        self.assertEqual(auto_worker_count(1000), 8)

    def test_auto_worker_count_custom_per_worker(self):
        self.assertEqual(auto_worker_count(100, per_worker=30), 4)
        self.assertEqual(auto_worker_count(100, max_workers=3, per_worker=30), 3)


class BenchOnFrameTests(unittest.TestCase):
    def _push_frame(self, seq: int, client_msg_id: str, content: str = "hello"):
        frame = ws_pb2.WsFrame()
        frame.type = ws_pb2.FRAME_TYPE_PUSH_MESSAGE
        frame.seq = seq
        payload = ws_pb2.PushMessagePayload(
            message_id=seq,
            conversation_id=10,
            client_msg_id=client_msg_id,
            content=content,
        )
        frame.payload = payload.SerializeToString()
        return frame

    def test_bench_on_frame_skips_frames_lock_and_retention(self):
        seen = []
        client = WsClient(
            url="ws://127.0.0.1:8888/ws",
            capture=False,
            retain_frames=False,
            bench_on_frame=lambda frame_type, payload, ts: seen.append(
                (frame_type, payload.conversation_id, payload.client_msg_id, ts)
            ),
        )
        client._on_message(None, self._push_frame(1, "cid-1").SerializeToString())
        self.assertEqual(len(seen), 1)
        self.assertEqual(seen[0][0], ws_pb2.FRAME_TYPE_PUSH_MESSAGE)
        self.assertEqual(seen[0][1], 10)
        self.assertEqual(seen[0][2], "cid-1")
        self.assertGreater(seen[0][3], 0)
        self.assertEqual(client.frames, [], "lightweight path must not retain frames")
        self.assertEqual(client.last_pending_seq(), 0)

    def test_bench_on_frame_unwraps_batch_envelope(self):
        seen = []
        client = WsClient(
            url="ws://127.0.0.1:8888/ws",
            capture=False,
            retain_frames=False,
            bench_on_frame=lambda frame_type, payload, ts: seen.append(
                (frame_type, payload.client_msg_id)
            ),
        )
        envelope = ws_pb2.WsFrame()
        envelope.type = ws_pb2.FRAME_TYPE_FRAME_BATCH
        envelope.payload = ws_pb2.FrameBatch(
            frames=[
                self._push_frame(1, "cid-1"),
                self._push_frame(2, "cid-2"),
            ]
        ).SerializeToString()
        client._on_message(None, envelope.SerializeToString())
        self.assertEqual(
            seen,
            [
                (ws_pb2.FRAME_TYPE_PUSH_MESSAGE, "cid-1"),
                (ws_pb2.FRAME_TYPE_PUSH_MESSAGE, "cid-2"),
            ],
        )

    def test_default_capture_mode_still_uses_on_frame(self):
        seen = []
        client = WsClient(
            url="ws://127.0.0.1:8888/ws",
            capture=False,
            retain_frames=True,
            on_frame=lambda received: seen.append(received.frame_type),
        )
        client._on_message(None, self._push_frame(1, "cid-1").SerializeToString())
        self.assertEqual(seen, [ws_pb2.FRAME_TYPE_PUSH_MESSAGE])
        self.assertEqual(len(client.frames), 1)


if __name__ == "__main__":
    unittest.main()
