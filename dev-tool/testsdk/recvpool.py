"""Multiprocess WebSocket receiver pool for benchmark clients.

A single Python process cannot saturate the gateway when a broadcast fans out to
hundreds of WebSocket connections: every connection has its own reader thread
and the GIL serializes frame parsing and callback work. ``ReceiverPool`` spreads
the receive-only connections over several worker processes while the main
process keeps the senders and the aggregated metrics.

Event tuples emitted to ``on_events`` (one flat list per batch):

* ``(EVENT_PUSH_MESSAGE, member_index, client_msg_id, content_len, received_at)``
* ``(EVENT_TIMELINE_CURSOR, member_index, message_id, received_at)``
* ``(EVENT_SERVER_ACK, member_index, client_msg_id, status, code, received_at)``

Workers use ``WsClient``'s lightweight ``bench_on_frame`` path (no ReceivedFrame,
no condition lock, no frame retention) and filter to the benchmark conversation.
"""

from __future__ import annotations

import multiprocessing as mp
import queue as queue_mod
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from typing import Any, Callable, List, Optional, Sequence, Tuple

from pb import ws_pb2
from .accounts import Account
from .ws import WsClient

EVENT_PUSH_MESSAGE = 0
EVENT_TIMELINE_CURSOR = 1
EVENT_SERVER_ACK = 2

MSG_READY = "ready"
MSG_EVENTS = "events"
MSG_DONE = "done"

FOCUS_REFRESH_S = 40.0
FLUSH_INTERVAL_S = 0.02
BATCH_MAX = 512


def split_items(items: Sequence[Any], workers: int) -> List[List[Any]]:
    """Round-robin split items into at most ``workers`` non-empty buckets."""

    workers = max(1, int(workers))
    buckets: List[List[Any]] = [[] for _ in range(workers)]
    for index, item in enumerate(items):
        buckets[index % workers].append(item)
    return [bucket for bucket in buckets if bucket]


def auto_worker_count(item_count: int, max_workers: int = 8, per_worker: int = 50) -> int:
    if item_count <= 0:
        return 0
    count = (item_count + per_worker - 1) // per_worker
    if item_count >= 20:
        count = max(2, count)
    return max(1, min(max_workers, count))


def _worker_main(
    worker_id: int,
    ws_url: str,
    conversation_id: int,
    items: Sequence[Tuple[int, Account, bool]],
    event_queue: Any,
    stop_event: Any,
) -> None:
    local_events: "queue_mod.SimpleQueue" = queue_mod.SimpleQueue()
    clients: List[WsClient] = []
    focused_clients: List[WsClient] = []
    lock = threading.Lock()
    ready: List[Tuple[int, bool]] = []

    def make_callback(member_index: int) -> Callable[[int, Any, float], None]:
        def on_frame(frame_type: int, payload: Any, received_at: float) -> None:
            if frame_type == ws_pb2.FRAME_TYPE_PUSH_MESSAGE:
                if int(payload.conversation_id) != conversation_id:
                    return
                local_events.put(
                    (
                        EVENT_PUSH_MESSAGE,
                        member_index,
                        payload.client_msg_id,
                        len(payload.content or ""),
                        received_at,
                    )
                )
            elif frame_type == ws_pb2.FRAME_TYPE_PUSH_TIMELINE_CURSOR:
                if int(payload.conversation_id) != conversation_id:
                    return
                local_events.put(
                    (
                        EVENT_TIMELINE_CURSOR,
                        member_index,
                        int(payload.message_id),
                        received_at,
                    )
                )
            elif frame_type == ws_pb2.FRAME_TYPE_SERVER_ACK:
                local_events.put(
                    (
                        EVENT_SERVER_ACK,
                        member_index,
                        payload.client_msg_id,
                        int(payload.status),
                        int(payload.code),
                        received_at,
                    )
                )

        return on_frame

    def connect(item: Tuple[int, Account, bool]) -> None:
        member_index, account, focused = item
        ws: Optional[WsClient] = None
        ok = False
        try:
            ws = WsClient(
                url=ws_url,
                token=account,
                timeout=15.0,
                capture=False,
                retain_frames=False,
                propagate_trace=False,
                trace_frames=False,
                on_frame=None,
                bench_on_frame=make_callback(member_index),
            )
            ws.connect()
            ok = ws.is_connected()
        except Exception:
            ok = False
        if ok and ws is not None:
            if focused:
                try:
                    ws.send_focus_conversation(conversation_id)
                except Exception:
                    pass
            with lock:
                clients.append(ws)
                if focused:
                    focused_clients.append(ws)
        elif ws is not None:
            try:
                ws.disconnect(record=False)
            except Exception:
                pass
        with lock:
            ready.append((member_index, ok))

    with ThreadPoolExecutor(max_workers=max(1, min(16, len(items)))) as executor:
        list(executor.map(connect, items))

    event_queue.put((MSG_READY, worker_id, ready))

    if not clients:
        event_queue.put((MSG_DONE, worker_id))
        return

    buffer: List[tuple] = []
    last_flush = time.monotonic()
    last_focus = time.monotonic()

    def flush() -> None:
        nonlocal buffer, last_flush
        if buffer:
            event_queue.put((MSG_EVENTS, worker_id, buffer))
            buffer = []
        last_flush = time.monotonic()

    while not stop_event.is_set():
        try:
            while len(buffer) < BATCH_MAX:
                buffer.append(local_events.get_nowait())
        except queue_mod.Empty:
            pass
        now = time.monotonic()
        if buffer and (len(buffer) >= BATCH_MAX or now - last_flush >= FLUSH_INTERVAL_S):
            flush()
        if focused_clients and now - last_focus >= FOCUS_REFRESH_S:
            for ws in focused_clients:
                try:
                    ws.send_focus_conversation(conversation_id)
                except Exception:
                    pass
            last_focus = now
        if not buffer:
            time.sleep(0.002)

    for ws in clients:
        try:
            ws.disconnect(record=False)
        except Exception:
            pass
    while True:
        try:
            buffer.append(local_events.get_nowait())
        except queue_mod.Empty:
            break
    flush()
    event_queue.put((MSG_DONE, worker_id))
    try:
        event_queue.close()
        event_queue.join_thread()
    except Exception:
        pass


class ReceiverPool:
    """Owns receive-only WebSocket connections across worker processes."""

    def __init__(
        self,
        ws_url: str,
        conversation_id: int,
        items: Sequence[Tuple[int, Account, bool]],
        *,
        on_events: Callable[[List[tuple]], None],
        workers: int = 0,
        max_workers: int = 8,
        per_worker: int = 50,
        start_method: str = "",
    ):
        self.ws_url = ws_url
        self.conversation_id = int(conversation_id)
        self.on_events = on_events
        self._items = list(items)
        requested = int(workers) if workers and workers > 0 else auto_worker_count(
            len(self._items), max_workers=max_workers, per_worker=per_worker
        )
        self._buckets = split_items(self._items, requested) if self._items else []
        self.workers = len(self._buckets)
        self._ready: List[Tuple[int, bool]] = []
        self._ready_workers = 0
        self._done_workers = 0
        self._cond = threading.Condition()
        self._drain_stop = threading.Event()
        self._drain_thread: Optional[threading.Thread] = None
        self._procs: List[Any] = []
        self._event_queue: Any = None
        self._stop_event: Any = None
        methods = mp.get_all_start_methods()
        method = start_method or (
            "fork"
            if sys.platform.startswith("linux") and "fork" in methods
            else "spawn"
        )
        self._ctx = mp.get_context(method)

    def start(self) -> None:
        if self.workers == 0:
            return
        self._event_queue = self._ctx.Queue()
        self._stop_event = self._ctx.Event()
        for worker_id, bucket in enumerate(self._buckets):
            proc = self._ctx.Process(
                target=_worker_main,
                args=(
                    worker_id,
                    self.ws_url,
                    self.conversation_id,
                    bucket,
                    self._event_queue,
                    self._stop_event,
                ),
                daemon=False,
            )
            proc.start()
            self._procs.append(proc)
        self._drain_thread = threading.Thread(target=self._drain_loop, daemon=True)
        self._drain_thread.start()

    def _drain_loop(self) -> None:
        while True:
            if self._drain_stop.is_set():
                with self._cond:
                    if self._done_workers >= self.workers:
                        return
            try:
                message = self._event_queue.get(timeout=0.05)
            except queue_mod.Empty:
                continue
            except (EOFError, OSError, ValueError):
                return
            kind = message[0]
            if kind == MSG_READY:
                _, worker_id, results = message
                with self._cond:
                    self._ready.extend(results)
                    self._ready_workers += 1
                    self._cond.notify_all()
            elif kind == MSG_EVENTS:
                _, _, events = message
                if events:
                    try:
                        self.on_events(events)
                    except Exception:
                        pass
            elif kind == MSG_DONE:
                with self._cond:
                    self._done_workers += 1
                    self._cond.notify_all()

    def wait_ready(self, timeout: float = 60.0) -> List[Tuple[int, bool]]:
        if self.workers == 0:
            return []
        deadline = time.monotonic() + timeout
        with self._cond:
            while self._ready_workers < self.workers:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    break
                self._cond.wait(timeout=remaining)
            return list(self._ready)

    def stop(self, timeout: float = 10.0) -> None:
        if self.workers == 0:
            return
        if self._stop_event is not None:
            self._stop_event.set()
        deadline = time.monotonic() + timeout
        for proc in self._procs:
            remaining = max(0.0, deadline - time.monotonic())
            proc.join(timeout=remaining)
            if proc.is_alive():
                proc.terminate()
                proc.join(timeout=1.0)
        with self._cond:
            while self._done_workers < self.workers:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    break
                self._cond.wait(timeout=remaining)
        self._drain_stop.set()
        if self._drain_thread is not None:
            self._drain_thread.join(timeout=2.0)
        try:
            if self._event_queue is not None:
                self._event_queue.close()
                self._event_queue.cancel_join_thread()
        except Exception:
            pass
