from __future__ import annotations

import os
import sys
import threading
import time
import uuid
from dataclasses import dataclass
from typing import Any, Callable, Mapping

import websocket
from google.protobuf import json_format

try:
    from pb import ws_pb2
except ImportError:
    sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    from pb import ws_pb2

from .auth import auth_headers
from .config import SDKConfig
from .redact import Redactor
from .state import StateTracker
from .trace import TraceRecorder, extract_trace_id
from .tracing import (
    TraceContext,
    apply_trace_headers,
    normalize_trace_id,
    trace_context_from_headers,
)


class WsError(RuntimeError):
    pass


class WsConnectionError(WsError):
    pass


class WsTimeoutError(WsError):
    pass


PAYLOAD_CLASSES: dict[int, Any] = {
    ws_pb2.FRAME_TYPE_SEND_MESSAGE: ws_pb2.SendMessagePayload,
    ws_pb2.FRAME_TYPE_HEARTBEAT: ws_pb2.HeartbeatPayload,
    ws_pb2.FRAME_TYPE_TYPING: ws_pb2.TypingPayload,
    ws_pb2.FRAME_TYPE_READ_RECEIPT: ws_pb2.ReadReceiptPayload,
    ws_pb2.FRAME_TYPE_ACK: ws_pb2.ClientAckPayload,
    ws_pb2.FRAME_TYPE_FOCUS_CONVERSATION: ws_pb2.FocusConversationPayload,
    ws_pb2.FRAME_TYPE_PUSH_MESSAGE: ws_pb2.PushMessagePayload,
    ws_pb2.FRAME_TYPE_PUSH_PRESENCE: ws_pb2.PushPresencePayload,
    ws_pb2.FRAME_TYPE_PUSH_NOTIFICATION: ws_pb2.PushNotificationPayload,
    ws_pb2.FRAME_TYPE_PUSH_TYPING: ws_pb2.PushTypingPayload,
    ws_pb2.FRAME_TYPE_RECONNECT: ws_pb2.ReconnectPayload,
    ws_pb2.FRAME_TYPE_SERVER_ACK: ws_pb2.ServerAckPayload,
    ws_pb2.FRAME_TYPE_TOKEN_EXPIRED: ws_pb2.TokenExpiredPayload,
    ws_pb2.FRAME_TYPE_PUSH_FRIEND_APPLICATION: ws_pb2.PushFriendApplicationPayload,
    ws_pb2.FRAME_TYPE_PUSH_READ_RECEIPT: ws_pb2.PushReadReceiptPayload,
    ws_pb2.FRAME_TYPE_PUSH_TIMELINE_CURSOR: ws_pb2.PushTimelineCursorPayload,
}

# WebSocket 子协议：声明客户端会解包 FRAME_TYPE_FRAME_BATCH 信封；网关回选后才会并帧。
FRAME_BATCH_SUBPROTOCOL = "aim.batch"
REPLAYABLE_PUSH_TYPES = {
    ws_pb2.FRAME_TYPE_PUSH_MESSAGE,
    ws_pb2.FRAME_TYPE_PUSH_NOTIFICATION,
    ws_pb2.FRAME_TYPE_PUSH_FRIEND_APPLICATION,
    ws_pb2.FRAME_TYPE_PUSH_READ_RECEIPT,
    ws_pb2.FRAME_TYPE_PUSH_TIMELINE_CURSOR,
}


def frame_type_name(frame_type: int) -> str:
    try:
        return ws_pb2.FrameType.Name(int(frame_type))
    except (ValueError, TypeError):
        return f"UNKNOWN({frame_type})"


def decode_payload(frame: Any) -> Any:
    payload_class = PAYLOAD_CLASSES.get(int(frame.type))
    if payload_class is None or not frame.payload:
        return None
    payload = payload_class()
    payload.ParseFromString(frame.payload)
    return payload


def payload_to_dict(payload: Any) -> dict[str, Any]:
    if payload is None:
        return {}
    if hasattr(payload, "SerializeToString"):
        return dict(
            json_format.MessageToDict(payload, preserving_proto_field_name=True)
        )
    if isinstance(payload, Mapping):
        return dict(payload)
    return {"raw": str(payload)}


@dataclass
class ReceivedFrame:
    frame: Any
    payload: Any
    payload_dict: dict[str, Any]
    frame_type: int
    frame_name: str
    received_at: float
    step_id: int | None = None

    @property
    def seq(self) -> int:
        return int(self.frame.seq)

    @property
    def type(self) -> int:
        return self.frame_type

    @property
    def trace_id(self) -> str | None:
        return getattr(self.frame, "trace_id", "") or None

    @property
    def traceparent(self) -> str:
        return getattr(self.frame, "traceparent", "") or ""

    @property
    def tracestate(self) -> str:
        return getattr(self.frame, "tracestate", "") or ""

    @property
    def ref_trace_id(self) -> str | None:
        return getattr(self.frame, "ref_trace_id", "") or None

    @property
    def origin_trace_id(self) -> str | None:
        if isinstance(self.payload_dict, dict):
            value = self.payload_dict.get("origin_trace_id")
            if value:
                return str(value)
        if self.frame_type in (
            ws_pb2.FRAME_TYPE_PUSH_MESSAGE,
            ws_pb2.FRAME_TYPE_PUSH_TIMELINE_CURSOR,
        ):
            return self.trace_id
        return None


def _frame_type_matches(received: ReceivedFrame, wanted: Any) -> bool:
    if wanted is None:
        return True
    if isinstance(wanted, int):
        return received.frame_type == wanted
    wanted_text = str(wanted).upper()
    actual = received.frame_name.upper()
    return wanted_text in (actual, actual.removeprefix("FRAME_TYPE_"))


class WsClient:
    """WebSocket primitive with protobuf encoding, frame waiting, and tracing."""

    def __init__(
        self,
        url: str | None = None,
        *,
        recorder: TraceRecorder | None = None,
        state: StateTracker | None = None,
        redactor: Redactor | None = None,
        token: Any = None,
        headers: Mapping[str, Any] | None = None,
        timeout: float = 15.0,
        on_frame: Callable[[ReceivedFrame], None] | None = None,
        bench_on_frame: Callable[[int, Any, float], None] | None = None,
        trace_frames: bool = True,
        propagate_trace: bool = True,
        trace_context: TraceContext | None = None,
        capture: bool = True,
        heartbeat_interval: float = 0.0,
        reconnect_max_retries: int = 0,
        reconnect_backoff: float = 1.0,
        retain_frames: bool = True,
    ):
        config = SDKConfig.from_env()
        self.url = url or config.ws_url
        self.recorder = recorder or TraceRecorder()
        self.state = state if state is not None else self.recorder.state
        self.redactor = redactor or self.recorder.redactor
        self.token = token
        self.headers: dict[str, Any] = dict(headers or {})
        self.timeout = timeout
        self.on_frame = on_frame
        self.bench_on_frame = bench_on_frame
        self.trace_frames = trace_frames
        self.propagate_trace = propagate_trace
        self.trace_context = trace_context
        self.capture = capture
        self.heartbeat_interval = float(heartbeat_interval)
        self.reconnect_max_retries = int(reconnect_max_retries)
        self.reconnect_backoff = float(reconnect_backoff)
        self.retain_frames = retain_frames
        self._heartbeat_timer: threading.Timer | None = None
        self._last_pending_seq = 0
        self._reconnect_count = 0
        self.trace_id: str | None = None
        self.handshake_response_headers: dict[str, Any] = {}

        self._ws: Any = None
        self._thread: threading.Thread | None = None
        self._connected = False
        self._connecting_error: str | None = None
        self._connected_event = threading.Event()
        self._seq = 0
        self._seq_lock = threading.Lock()
        self._lock = threading.RLock()
        self._cond = threading.Condition(self._lock)
        self._frames: list[ReceivedFrame] = []
        self._consumed: set[int] = set()
        # server seq → trace id of the received frame; used to fill ref_trace_id
        # when acknowledging that frame.
        self._frame_trace_ids: dict[int, str] = {}
        # message id → origin trace id of its push; used to fill ref_trace_id
        # when sending a read receipt for that message.
        self._message_trace_ids: dict[int, str] = {}
        # 收到的 FRAME_TYPE_FRAME_BATCH 信封数（内层帧按单帧计入 _frames）。
        self.batch_count = 0

    @property
    def frames(self) -> list[ReceivedFrame]:
        with self._lock:
            return list(self._frames)

    def is_connected(self) -> bool:
        return self._connected and self._ws is not None

    def last_pending_seq(self) -> int:
        with self._seq_lock:
            return self._last_pending_seq

    def set_token(self, token: Any) -> None:
        self.token = token

    def _next_seq(self) -> int:
        with self._seq_lock:
            self._seq += 1
            return self._seq

    def _connection_headers(self) -> dict[str, Any]:
        headers = dict(self.headers)
        headers.update(auth_headers(self.token))
        return headers

    def connect(self, timeout: float | None = None) -> None:
        if self.is_connected():
            return
        connect_timeout = timeout if timeout is not None else self.timeout
        started = time.perf_counter()
        before = self.state.snapshot() if self.capture else {}
        headers = self._connection_headers()
        self._connecting_error = None
        self._connected_event.clear()
        self.handshake_response_headers = {}
        self.trace_id = None
        if self.capture and self.propagate_trace:
            base_context = self.trace_context or self.recorder.current_trace_context()
            if base_context is not None:
                headers, handshake_trace = apply_trace_headers(headers, base_context)
                if handshake_trace is not None:
                    self.trace_id = handshake_trace.trace_id
        if self.capture and self.trace_id is None:
            existing_trace = trace_context_from_headers(headers)
            if existing_trace is not None:
                self.trace_id = existing_trace.trace_id
        try:
            self._ws = websocket.WebSocketApp(
                self.url,
                header=headers,
                subprotocols=[FRAME_BATCH_SUBPROTOCOL],
                on_open=self._on_open,
                on_message=self._on_message,
                on_error=self._on_error,
                on_close=self._on_close,
            )
            self._thread = threading.Thread(target=self._run_forever, daemon=True)
            self._thread.start()
        except Exception as exc:
            self._ws = None
            error_text = f"{type(exc).__name__}: {exc}"
            self._record_connect(started, before, headers, False, error_text)
            raise WsConnectionError(error_text) from exc
        signaled = self._connected_event.wait(connect_timeout)
        if not signaled:
            error_text = (
                self._connecting_error or f"connect timed out after {connect_timeout}s"
            )
            self.disconnect(record=False)
            self._record_connect(started, before, headers, False, error_text)
            raise WsConnectionError(error_text)
        if not self._connected:
            error_text = (
                self._connecting_error or "websocket connection closed before opening"
            )
            self.disconnect(record=False)
            self._record_connect(started, before, headers, False, error_text)
            raise WsConnectionError(error_text)
        self._record_connect(started, before, headers, True, None)
        self._reconnect_count = 0
        self._start_heartbeat()

    def _record_connect(
        self,
        started: float,
        before: dict[str, Any],
        headers: Mapping[str, Any],
        ok: bool,
        error: str | None,
    ) -> None:
        if not self.capture:
            return
        elapsed_ms = (time.perf_counter() - started) * 1000.0
        self.recorder.record_ws(
            direction="connect",
            url=self.url,
            frame_type="CONNECT",
            frame_seq=None,
            payload=headers,
            duration_ms=elapsed_ms,
            status=101 if ok else None,
            error=error,
            ok=ok,
            state_diff=self.state.diff(before),
            trace_id=self.trace_id,
            response_headers=self.handshake_response_headers,
        )

    def _run_forever(self) -> None:
        try:
            self._ws.run_forever()
        except Exception as exc:
            self._connecting_error = f"{type(exc).__name__}: {exc}"
            self._connected_event.set()

    def _on_open(self, ws: Any) -> None:
        sock = getattr(ws, "sock", None)
        raw_headers = getattr(sock, "headers", None) if sock is not None else None
        if raw_headers:
            try:
                self.handshake_response_headers = {
                    str(key): value for key, value in dict(raw_headers).items()
                }
            except Exception:
                self.handshake_response_headers = {}
        if self.capture and self.handshake_response_headers:
            response_trace = trace_context_from_headers(self.handshake_response_headers)
            if response_trace is not None:
                self.trace_id = response_trace.trace_id
            elif extract_trace_id(self.handshake_response_headers):
                self.trace_id = extract_trace_id(self.handshake_response_headers)
        self._connected = True
        self._connecting_error = None
        self._connected_event.set()

    def _on_error(self, ws: Any, error: Any) -> None:
        self._connecting_error = str(error)
        if not self._connected:
            self._connected_event.set()

    def _on_close(self, ws: Any, status: Any, msg: Any) -> None:
        self._connected = False
        self._stop_heartbeat()
        if not self._connected_event.is_set():
            self._connected_event.set()

    def _on_message(self, ws: Any, data: bytes) -> None:
        try:
            frame = ws_pb2.WsFrame()
            if isinstance(data, str):
                data = data.encode("utf-8")
            frame.ParseFromString(data)
        except Exception as exc:
            self._record_parse_error(exc)
            return

        if int(frame.type) == ws_pb2.FRAME_TYPE_FRAME_BATCH:
            # 并帧信封：seq 恒为 0，不参与 pending/ACK；内层帧按原顺序逐条处理，
            # 每条内层帧与未并帧时完全一致。单条内层帧解码失败不影响其余帧。
            batch = ws_pb2.FrameBatch()
            try:
                batch.ParseFromString(frame.payload)
            except Exception as exc:
                self._record_parse_error(exc)
                return
            with self._lock:
                self.batch_count += 1
            for inner in batch.frames:
                self._handle_frame(inner)
            return

        self._handle_frame(frame)

    def _handle_frame(self, frame: Any) -> None:
        if self.bench_on_frame is not None and not self.capture:
            # 压测轻量接收路径：跳过 ReceivedFrame/dataclass、_cond 锁与帧留存，
            # 只解 payload 后回调 (frame_type, payload, received_at)，降低客户端占用。
            try:
                payload = decode_payload(frame)
                if payload is not None:
                    self.bench_on_frame(int(frame.type), payload, time.time())
            except Exception as exc:
                self._record_parse_error(exc)
            return
        try:
            payload = decode_payload(frame)
            payload_dict = payload_to_dict(payload) if self.capture else {}
            received = ReceivedFrame(
                frame=frame,
                payload=payload,
                payload_dict=payload_dict,
                frame_type=int(frame.type),
                frame_name=frame_type_name(int(frame.type)),
                received_at=time.time(),
            )
            if self.capture:
                frame_trace_id = received.trace_id or ""
                origin_trace_id = received.origin_trace_id or frame_trace_id
            else:
                frame_trace_id = ""
                origin_trace_id = ""
            with self._cond:
                if self.retain_frames:
                    self._frames.append(received)
                if self.capture:
                    if frame_trace_id and received.seq > 0:
                        self._frame_trace_ids[received.seq] = frame_trace_id
                    if origin_trace_id:
                        message_id = (
                            payload_dict.get("message_id")
                            if isinstance(payload_dict, dict)
                            else None
                        )
                        try:
                            if message_id:
                                self._message_trace_ids[int(message_id)] = origin_trace_id
                        except (TypeError, ValueError):
                            pass
                if (
                    received.seq > 0
                    and received.frame_type in REPLAYABLE_PUSH_TYPES
                    and received.seq > self._last_pending_seq
                ):
                    self._last_pending_seq = received.seq
                self._cond.notify_all()
            if self.capture and self.trace_frames:
                step = self.recorder.record_ws(
                    direction="recv",
                    url=self.url,
                    frame_type=received.frame_name,
                    frame_seq=received.seq,
                    payload=payload_dict,
                    trace_id=received.trace_id,
                    frame_trace={
                        "traceparent": received.traceparent,
                        "tracestate": received.tracestate,
                        "trace_id": received.trace_id or "",
                        "ref_trace_id": received.ref_trace_id or "",
                        "origin_trace_id": received.origin_trace_id or "",
                    },
                )
                received.step_id = step.get("seq")
            if self.on_frame is not None:
                try:
                    self.on_frame(received)
                except Exception:
                    pass
        except Exception as exc:
            self._record_parse_error(exc)

    def _record_parse_error(self, exc: Exception) -> None:
        error_text = f"{type(exc).__name__}: {exc}"
        if self.capture and self.trace_frames:
            self.recorder.record_ws(
                direction="recv",
                url=self.url,
                frame_type="PARSE_ERROR",
                frame_seq=None,
                payload={"error": error_text},
                ok=False,
                error=error_text,
            )

    def _serialize_payload(self, payload_msg: Any) -> tuple[bytes, dict[str, Any]]:
        if payload_msg is None:
            return b"", {}
        if hasattr(payload_msg, "SerializeToString"):
            return payload_msg.SerializeToString(), (
                payload_to_dict(payload_msg) if self.capture else {}
            )
        if isinstance(payload_msg, (bytes, bytearray)):
            return bytes(payload_msg), {
                "raw": bytes(payload_msg).decode("utf-8", errors="replace")
            }
        raise TypeError(f"unsupported payload type: {type(payload_msg)!r}")

    def send_frame(
        self,
        frame_type: int,
        payload_msg: Any = None,
        *,
        ref_trace_id: str | None = None,
    ) -> int:
        if not self.is_connected():
            raise WsConnectionError("websocket not connected")
        frame = ws_pb2.WsFrame()
        frame.type = int(frame_type)
        frame.seq = self._next_seq()
        frame.timestamp = int(time.time() * 1000)
        payload_bytes, payload_dict = self._serialize_payload(payload_msg)
        if payload_bytes:
            frame.payload = payload_bytes
        if not self.capture:
            data = frame.SerializeToString()
            try:
                self._ws.send(data, opcode=websocket.ABNF.OPCODE_BINARY)
            except Exception as exc:
                error_text = f"{type(exc).__name__}: {exc}"
                raise WsConnectionError(error_text) from exc
            return int(frame.seq)
        ref_id = normalize_trace_id(ref_trace_id) if ref_trace_id else None
        if ref_trace_id:
            frame.ref_trace_id = str(ref_trace_id)
        frame_trace_id: str | None = None
        if self.propagate_trace:
            base_context = self.trace_context or self.recorder.current_trace_context()
            request_context: TraceContext | None = None
            if ref_id is not None:
                if base_context is not None and base_context.trace_id == ref_id:
                    request_context = base_context.child()
                else:
                    request_context = TraceContext.for_trace_id(ref_id)
            elif base_context is not None:
                request_context = base_context.child()
            if request_context is not None:
                frame.traceparent = request_context.traceparent
                if request_context.tracestate:
                    frame.tracestate = request_context.tracestate
                frame_trace_id = request_context.trace_id
        if frame_trace_id is None and ref_id is not None:
            frame_trace_id = ref_id
        frame_trace = {
            "traceparent": frame.traceparent,
            "tracestate": frame.tracestate,
            "trace_id": frame.trace_id,
            "ref_trace_id": frame.ref_trace_id,
        }
        data = frame.SerializeToString()
        name = frame_type_name(int(frame_type))
        started = time.perf_counter()
        try:
            self._ws.send(data, opcode=websocket.ABNF.OPCODE_BINARY)
        except Exception as exc:
            elapsed_ms = (time.perf_counter() - started) * 1000.0
            error_text = f"{type(exc).__name__}: {exc}"
            self.recorder.record_ws(
                direction="send",
                url=self.url,
                frame_type=name,
                frame_seq=frame.seq,
                payload=payload_dict,
                duration_ms=elapsed_ms,
                ok=False,
                error=error_text,
                trace_id=frame_trace_id,
                frame_trace=frame_trace,
            )
            raise WsConnectionError(error_text) from exc
        elapsed_ms = (time.perf_counter() - started) * 1000.0
        if self.trace_frames:
            self.recorder.record_ws(
                direction="send",
                url=self.url,
                frame_type=name,
                frame_seq=frame.seq,
                payload=payload_dict,
                duration_ms=elapsed_ms,
                trace_id=frame_trace_id,
                frame_trace=frame_trace,
            )
        return int(frame.seq)

    def send_message(
        self,
        conversation_id: int,
        content: str,
        message_type: str = "text",
        client_msg_id: str = "",
        mentions: list[str] | None = None,
    ) -> str:
        payload = ws_pb2.SendMessagePayload()
        payload.conversation_id = int(conversation_id)
        payload.message_type = message_type
        payload.content = content
        client_msg_id = client_msg_id or str(uuid.uuid4())
        payload.client_msg_id = client_msg_id
        if mentions:
            payload.mentions.extend(str(item) for item in mentions)
        self.send_frame(ws_pb2.FRAME_TYPE_SEND_MESSAGE, payload)
        return client_msg_id

    def send_heartbeat(self, last_seq: int | None = None) -> int:
        payload = ws_pb2.HeartbeatPayload()
        if last_seq is None:
            last_seq = self.last_pending_seq()
        payload.last_seq = max(int(last_seq), 0)
        return self.send_frame(ws_pb2.FRAME_TYPE_HEARTBEAT, payload)

    def send_typing(self, conversation_id: int) -> int:
        payload = ws_pb2.TypingPayload()
        payload.conversation_id = int(conversation_id)
        return self.send_frame(ws_pb2.FRAME_TYPE_TYPING, payload)

    def send_read_receipt(
        self,
        conversation_id: int,
        last_read_message_id: int,
        *,
        ref_trace_id: str | None = None,
    ) -> int:
        payload = ws_pb2.ReadReceiptPayload()
        payload.conversation_id = int(conversation_id)
        payload.last_read_message_id = int(last_read_message_id)
        if ref_trace_id is None:
            with self._lock:
                ref_trace_id = self._message_trace_ids.get(int(last_read_message_id))
        return self.send_frame(
            ws_pb2.FRAME_TYPE_READ_RECEIPT, payload, ref_trace_id=ref_trace_id
        )

    def send_ack(self, ack_seq: int, *, ref_trace_id: str | None = None) -> int:
        payload = ws_pb2.ClientAckPayload()
        payload.ack_seq = max(int(ack_seq), 0)
        with self._seq_lock:
            if payload.ack_seq > self._last_pending_seq:
                self._last_pending_seq = payload.ack_seq
        if ref_trace_id is None:
            with self._lock:
                ref_trace_id = self._frame_trace_ids.get(int(ack_seq))
        return self.send_frame(
            ws_pb2.FRAME_TYPE_ACK, payload, ref_trace_id=ref_trace_id
        )

    def send_focus_conversation(self, conversation_id: int) -> int:
        """Report which conversation this device is viewing; 0 leaves focus.

        The server stores the value with a TTL, so a client staying in a
        conversation must call this periodically (about every FocusTTL/3).
        """
        payload = ws_pb2.FocusConversationPayload()
        payload.conversation_id = max(int(conversation_id), 0)
        return self.send_frame(ws_pb2.FRAME_TYPE_FOCUS_CONVERSATION, payload)

    def wait_for_frame(
        self,
        predicate: Callable[[ReceivedFrame], bool] | None = None,
        *,
        frame_type: Any = None,
        timeout: float = 5.0,
        consume: bool = True,
    ) -> ReceivedFrame:
        deadline = time.monotonic() + timeout
        with self._cond:
            while True:
                for index, received in enumerate(self._frames):
                    if consume and index in self._consumed:
                        continue
                    if not _frame_type_matches(received, frame_type):
                        continue
                    if predicate is not None and not predicate(received):
                        continue
                    if consume:
                        self._consumed.add(index)
                    return received
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    break
                self._cond.wait(remaining)
        label = frame_type if frame_type is not None else "any frame"
        raise WsTimeoutError(f"timed out waiting for {label} after {timeout}s")

    def recv(self, timeout: float = 5.0, consume: bool = True) -> ReceivedFrame:
        return self.wait_for_frame(timeout=timeout, consume=consume)


    def _start_heartbeat(self) -> None:
        self._stop_heartbeat()
        if self.heartbeat_interval <= 0:
            return

        def _tick() -> None:
            if not self._connected or self._ws is None:
                return
            try:
                self.send_heartbeat()
            except Exception:
                pass
            if self._connected and self._ws is not None:
                self._heartbeat_timer = threading.Timer(
                    self.heartbeat_interval, _tick
                )
                self._heartbeat_timer.daemon = True
                self._heartbeat_timer.start()

        self._heartbeat_timer = threading.Timer(self.heartbeat_interval, _tick)
        self._heartbeat_timer.daemon = True
        self._heartbeat_timer.start()

    def _stop_heartbeat(self) -> None:
        timer = self._heartbeat_timer
        self._heartbeat_timer = None
        if timer is not None:
            timer.cancel()

    def reconnect(self, max_retries: int | None = None) -> bool:
        retries = (
            self.reconnect_max_retries if max_retries is None else max_retries
        )
        retries = max(0, int(retries))
        if retries == 0:
            return False
        for attempt in range(retries):
            if attempt > 0:
                time.sleep(self.reconnect_backoff * (2 ** (attempt - 1)))
            self.disconnect(record=False)
            try:
                self.connect()
            except WsConnectionError:
                continue
            if self.is_connected():
                return True
        return False

    def ensure_connected(self, max_retries: int = 1) -> bool:
        if self.is_connected():
            return True
        return self.reconnect(max_retries=max_retries)

    def disconnect(self, record: bool = True) -> None:
        was_connected = self._connected
        self._stop_heartbeat()
        self._connected = False
        ws = self._ws
        self._ws = None
        if ws is not None:
            try:
                ws.close()
            except Exception:
                pass
        thread = self._thread
        self._thread = None
        if (
            thread is not None
            and thread.is_alive()
            and thread is not threading.current_thread()
        ):
            thread.join(timeout=0.5)
        if record and was_connected and self.capture:
            self.recorder.record(
                kind="ws",
                name="WS_DISCONNECT",
                method="WS_DISCONNECT",
                url=self.url,
                status=None,
                duration_ms=None,
                request_summary=None,
                response_summary={"connected": False},
                trace_id=None,
                state_diff={},
                ok=True,
                error=None,
            )

    def __enter__(self) -> "WsClient":
        self.connect()
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        self.disconnect()
        return False
