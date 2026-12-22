// Package ws provides WebSocket connection management and gRPC GatewayService implementation.
package ws

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	pb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"
	wspb "github.com/hellopoisonx/aim/shared/proto/ws/pb"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/zeromicro/go-zero/core/logc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	// SubprotocolFrameBatch is the WebSocket subprotocol a client offers to
	// declare that it unwraps FRAME_TYPE_FRAME_BATCH envelopes. Connections
	// that do not negotiate it always receive one frame per message.
	SubprotocolFrameBatch = "aim.batch"

	connectionWriteQueueSize = 64
	// connectionWriteTimeout bounds one socket write.
	connectionWriteTimeout = 5 * time.Second

	tracerName = "github.com/hellopoisonx/aim/app/gateway/api"
)

var (
	errConnectionWriterClosed = errors.New("connection writer closed")
	errWriteQueueFull         = errors.New("connection write queue full")

	// enqueueTimeout bounds how long a fan-out waits for a connection's write
	// queue to make room before that connection is counted as failed. A var
	// so tests can shorten it.
	enqueueTimeout = 2 * time.Second
)

// FrameBatchConf bounds opportunistic frame coalescing on one connection.
type FrameBatchConf struct {
	// MaxFrames is the largest number of frames coalesced into one message.
	MaxFrames int
	// MaxBytes caps the encoded envelope size. It must stay below what
	// clients accept as one message (coder/websocket defaults to 32 KiB).
	MaxBytes int
}

// Enabled reports whether the connection coalesces queued frames. Only a
// client that negotiated SubprotocolFrameBatch gets an enabled conf.
func (c FrameBatchConf) Enabled() bool {
	return c.MaxFrames > 1 && c.MaxBytes > 0
}

// FrameBatchConf returns the coalescing limits of the connection.
func (c *Connection) FrameBatchConf() FrameBatchConf {
	if c == nil {
		return FrameBatchConf{}
	}

	return c.batchConf
}

// RegisterOption customises a Connection at Register time.
type RegisterOption func(*Connection)

// WithFrameBatching lets the connection writer coalesce queued frames into
// FRAME_TYPE_FRAME_BATCH envelopes. A disabled conf keeps one frame per
// message; only clients that negotiated SubprotocolFrameBatch may be given
// an enabled conf, since other clients drop envelopes as unknown frames.
func WithFrameBatching(conf FrameBatchConf) RegisterOption {
	return func(c *Connection) {
		if conf.Enabled() {
			c.batchConf = conf
		}
	}
}

// writeRequest is one frame queued for the connection writer.
type writeRequest struct {
	ctx        context.Context
	frame      *wspb.WsFrame
	spanAttrs  []attribute.KeyValue
	result     chan error
	skipReplay bool // 重放路径的帧不再进 pending 队列
}

func (r writeRequest) complete(err error) {
	if r.result == nil {
		return
	}

	select {
	case r.result <- err:
	default:
	}
}

// preparedWrite is a dequeued request with its seq assigned and its
// ws.write_frame span open, ready to be written.
type preparedWrite struct {
	req   writeRequest
	frame *wspb.WsFrame
	span  trace.Span
}

func newConnection(identity authctx.Identity, conn *websocket.Conn, cancel context.CancelFunc, lastSeen int64) *Connection {
	connection := &Connection{
		ID:       uuid.NewString(),
		Identity: identity,
		Cancel:   cancel,
		Conn:     conn,
		LastSeen: lastSeen,
	}

	if conn != nil {
		connection.writeCh = make(chan writeRequest, connectionWriteQueueSize)
		connection.writerStop = make(chan struct{})
		connection.writerDone = make(chan struct{})
	}

	return connection
}

func (c *Connection) nextServerSeq() int64 {
	return c.serverSeq.Add(1)
}

func (c *Connection) startWriter(ctx context.Context) {
	if c == nil || c.writeCh == nil {
		return
	}

	if ctx == nil {
		ctx = context.Background()
	}

	go c.writerLoop(ctx)
}

func (c *Connection) stopWriter() {
	if c == nil || c.writerStop == nil || c.writerDone == nil {
		return
	}

	c.writerStopOnce.Do(func() {
		close(c.writerStop)
		<-c.writerDone
	})
}

// writerLoop is the only WebSocket writer of the connection. It takes one
// queued frame and writes it together with whatever else is already queued
// when the client negotiated frame batching.
func (c *Connection) writerLoop(ctx context.Context) {
	defer close(c.writerDone)

	for {
		select {
		case <-ctx.Done():
			c.failPendingWrites(ctx.Err())
			return
		case <-c.writerStop:
			c.failPendingWrites(errConnectionWriterClosed)
			return
		case req := <-c.writeCh:
			c.flush(req)
		}
	}
}

// flush writes first and, when the client negotiated aim.batch, every frame
// already queued behind it, as one WebSocket message. It never waits for more
// frames: coalescing is opportunistic, so an idle connection still gets each
// frame out immediately.
func (c *Connection) flush(first writeRequest) {
	batch := []writeRequest{first}
	if c.batchConf.Enabled() {
		batch = c.drainQueued(batch)
	}

	prepared := make([]preparedWrite, 0, len(batch))
	for _, req := range batch {
		prepared = append(prepared, c.prepare(req, len(batch)))
	}

	var err error
	if len(prepared) == 1 {
		err = c.writeEncoded(prepared[0].req.ctx, prepared[0].frame)
	} else {
		err = c.writeEnvelope(prepared[0].req.ctx, prepared)
	}

	for _, p := range prepared {
		c.finish(p, err)
	}
}

// drainQueued appends every request already waiting in the channel, up to the
// batch limits. It never blocks.
func (c *Connection) drainQueued(batch []writeRequest) []writeRequest {
	size := frameSize(batch[0].frame)
	for len(batch) < c.batchConf.MaxFrames && size < c.batchConf.MaxBytes {
		select {
		case req := <-c.writeCh:
			batch = append(batch, req)
			size += frameSize(req.frame)
		default:
			return batch
		}
	}

	return batch
}

// frameSize estimates the encoded size of frame for batch accounting.
func frameSize(frame *wspb.WsFrame) int {
	const header = 32
	return header + len(frame.GetPayload()) + len(frame.GetTraceId()) + len(frame.GetTraceparent()) +
		len(frame.GetTracestate()) + len(frame.GetRefTraceId())
}

// prepare assigns the connection's server seq, stamps the trace id and opens
// the ws.write_frame span. The span starts at the write rather than at
// enqueue, so its duration is the socket write and not the queue wait.
func (c *Connection) prepare(req writeRequest, batchSize int) preparedWrite {
	frame := req.frame
	if frame.GetSeq() == 0 {
		frame.Seq = c.nextServerSeq()
	}

	StampTraceID(req.ctx, frame)

	attrs := make([]attribute.KeyValue, 0, len(req.spanAttrs)+4)
	for _, attr := range req.spanAttrs {
		// The writer owns these two keys; drop caller copies so a span never
		// carries the same key twice.
		if attr.Key == "ws.frame_type" || attr.Key == "ws.connection_id" {
			continue
		}
		attrs = append(attrs, attr)
	}

	attrs = append(attrs,
		attribute.String("ws.frame_type", frame.GetType().String()),
		attribute.String("ws.connection_id", c.ID),
		attribute.Int64("ws.frame_seq", frame.GetSeq()),
		attribute.Int("ws.batch_size", batchSize),
	)

	_, span := otel.Tracer(tracerName).Start(req.ctx, "ws.write_frame",
		trace.WithAttributes(attrs...),
		trace.WithSpanKind(trace.SpanKindInternal),
	)

	return preparedWrite{req: req, frame: frame, span: span}
}

// finish closes the write of p: the span ends, a written replayable frame
// joins the pending queue, and the enqueueing caller learns the outcome.
func (c *Connection) finish(p preparedWrite, err error) {
	if err != nil {
		p.span.RecordError(err)
		p.span.SetStatus(otelcodes.Error, err.Error())
	}

	p.span.End()

	if err == nil && !p.req.skipReplay {
		c.recordReplay(p.frame)
	}

	p.req.complete(err)
}

func (c *Connection) failPendingWrites(err error) {
	for {
		select {
		case req := <-c.writeCh:
			req.complete(err)
		default:
			return
		}
	}
}

// recordReplay 记录已写出的可重放帧到 pending 队列。调用点保证
// frame.Seq 已被 writerLoop 分配。
func (c *Connection) recordReplay(frame *wspb.WsFrame) {
	if c == nil || c.replay == nil || frame == nil {
		return
	}

	if !IsReplayable(frame.GetType()) {
		return
	}

	c.replay.Append(c.Identity, frame)
}

// writeEncoded writes one prepared frame to the socket.
func (c *Connection) writeEncoded(ctx context.Context, frame *wspb.WsFrame) error {
	data, err := EncodeFrame(frame)
	if err != nil {
		return fmt.Errorf("encode frame: %w", err)
	}

	return c.write(ctx, data)
}

// writeEnvelope wraps the prepared frames in one FRAME_TYPE_FRAME_BATCH
// message and writes it. The envelope carries seq 0 and no trace id: it is
// transport only, and every inner frame keeps its own seq and trace id so
// ACK, pending and replay stay per frame.
func (c *Connection) writeEnvelope(ctx context.Context, prepared []preparedWrite) error {
	envelope := &wspb.FrameBatch{}
	for _, p := range prepared {
		envelope.Frames = append(envelope.Frames, p.frame)
	}

	payloadBytes, err := EncodePayload(envelope)
	if err != nil {
		return fmt.Errorf("encode frame batch: %w", err)
	}

	data, err := EncodeFrame(BuildFrame(wspb.FrameType_FRAME_TYPE_FRAME_BATCH, 0, payloadBytes))
	if err != nil {
		return fmt.Errorf("encode frame batch: %w", err)
	}

	return c.write(ctx, data)
}

func (c *Connection) write(ctx context.Context, data []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	if c.Conn == nil {
		return fmt.Errorf("connection is nil")
	}

	writeCtx, cancel := context.WithTimeout(ctx, connectionWriteTimeout)
	defer cancel()

	return c.Conn.Write(writeCtx, websocket.MessageBinary, data)
}

// PendingWrite is one frame queued on a connection whose socket write may
// still be in flight.
type PendingWrite struct {
	conn   *Connection
	result <-chan error
}

// Wait returns the write outcome: nil on success, the write error on failure,
// a ctx error when the caller stops waiting, or errConnectionWriterClosed
// when the connection went away before the frame was written. Frames still in
// flight keep being written by the connection writer after Wait returns.
func (p PendingWrite) Wait(ctx context.Context) error {
	select {
	case err := <-p.result:
		return err
	default:
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.conn.writerDone:
		return errConnectionWriterClosed
	case <-p.conn.writerStop:
		return errConnectionWriterClosed
	case err := <-p.result:
		return err
	}
}

// PendingWrites is the set of writes one fan-out queued. The caller waits for
// all of them at once, so the connection writers run in parallel instead of
// one after another.
type PendingWrites struct {
	items []PendingWrite

	enqueueFailed int32
	enqueueErr    error
}

func (p *PendingWrites) Add(w PendingWrite) {
	if p != nil {
		p.items = append(p.items, w)
	}
}

// RecordEnqueueError accounts a frame that never reached a connection queue.
func (p *PendingWrites) RecordEnqueueError(err error) {
	if p != nil && err != nil {
		p.enqueueFailed++
		p.enqueueErr = err
	}
}

// Len is the number of frames the fan-out attempted, queued or not.
func (p *PendingWrites) Len() int {
	if p == nil {
		return 0
	}

	return len(p.items) + int(p.enqueueFailed)
}

// Wait blocks until every queued write has finished or ctx is done. written
// and failed count finished writes (failed includes frames that never got
// queued); inflight counts writes still unfinished when ctx ended. lastErr is
// the last write error and is nil when nothing failed.
func (p *PendingWrites) Wait(ctx context.Context, op string) (written, failed, inflight int32, lastErr error) {
	if p == nil {
		return 0, 0, 0, nil
	}

	failed, lastErr = p.enqueueFailed, p.enqueueErr

	for i, w := range p.items {
		err := w.Wait(ctx)
		// A done ctx means the caller stopped waiting, whatever the write
		// itself did; those frames stay with the connection writers.
		if ctx.Err() != nil {
			inflight = int32(len(p.items) - i) //nolint:gosec // bounded by a single fan-out's queue size

			return written, failed, inflight, lastErr
		}

		if err == nil {
			written++

			continue
		}

		failed++
		lastErr = err
		logc.Errorf(ctx, "%s: failed to write to user_id=%d device_id=%s: %v",
			op, w.conn.Identity.UserID, w.conn.Identity.DeviceID, err)
	}

	return written, failed, inflight, lastErr
}

// enqueueFrame queues frame for the connection writer without waiting for the
// socket write. The frame is copied per connection (seq and trace id are
// assigned by the writer on its own copy) but the payload bytes are shared,
// so a fan-out encodes once and hands the same frame to every recipient.
func (c *Connection) enqueueFrame(ctx context.Context, frame *wspb.WsFrame, attrs []attribute.KeyValue, skipReplay bool) (PendingWrite, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if c.Conn == nil {
		return PendingWrite{}, fmt.Errorf("connection is nil")
	}

	if frame == nil {
		return PendingWrite{}, fmt.Errorf("frame is nil")
	}

	req := writeRequest{
		ctx:        ctx,
		frame:      shallowCopyFrame(frame),
		spanAttrs:  attrs,
		result:     make(chan error, 1),
		skipReplay: skipReplay,
	}

	if c.writeCh == nil {
		// No writer goroutine: write inline so the frame still gets its seq
		// and span.
		p := c.prepare(req, 1)
		err := c.writeEncoded(ctx, req.frame)
		c.finish(p, err)

		return PendingWrite{conn: c, result: req.result}, nil
	}

	// A gone writer reports here instead of leaving the frame in a queue
	// nobody drains.
	select {
	case <-c.writerDone:
		return PendingWrite{}, errConnectionWriterClosed
	case <-c.writerStop:
		return PendingWrite{}, errConnectionWriterClosed
	default:
	}

	// Fast path: the writer keeps up, the frame goes straight in.
	select {
	case c.writeCh <- req:
		return PendingWrite{conn: c, result: req.result}, nil
	default:
	}

	// The queue is full: wait a bounded time for the writer to drain it, so a
	// slow client fails its own frame instead of stalling the whole fan-out.
	timer := time.NewTimer(enqueueTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return PendingWrite{}, ctx.Err()
	case <-c.writerDone:
		return PendingWrite{}, errConnectionWriterClosed
	case <-c.writerStop:
		return PendingWrite{}, errConnectionWriterClosed
	case <-timer.C:
		return PendingWrite{}, errWriteQueueFull
	case c.writeCh <- req:
	}

	return PendingWrite{conn: c, result: req.result}, nil
}

// shallowCopyFrame returns a per-connection copy of frame that shares the
// payload bytes. The writer sets Seq and TraceId on its own copy; the payload
// is never mutated, so every recipient can point at the same bytes.
func shallowCopyFrame(frame *wspb.WsFrame) *wspb.WsFrame {
	return &wspb.WsFrame{
		Type:        frame.GetType(),
		Seq:         frame.GetSeq(),
		Payload:     frame.GetPayload(),
		Timestamp:   frame.GetTimestamp(),
		Traceparent: frame.GetTraceparent(),
		Tracestate:  frame.GetTracestate(),
		TraceId:     frame.GetTraceId(),
		RefTraceId:  frame.GetRefTraceId(),
	}
}

// GatewayServer implements the GatewayServiceServer interface.
//
// Every push RPC reports delivery failure through its returned error only; the
// Success/AffectedCount fields describe a delivery that did not fail.
type GatewayServer struct {
	pb.UnimplementedGatewayServiceServer
	manager *Manager
}

// NewGatewayServer creates a new GatewayServer instance.
func NewGatewayServer(manager *Manager) *GatewayServer {
	return &GatewayServer{
		manager: manager,
	}
}

// enqueueEach queues frame for every connection, skipping those for which
// skip returns true. Encode once, share the payload, and let every connection
// writer run in parallel; the caller waits on pending afterwards. A
// connection whose queue stays full for enqueueTimeout is counted as failed
// and the fan-out moves on.
func (s *GatewayServer) enqueueEach(ctx context.Context, op string, connections []*Connection, frame *wspb.WsFrame, attrs []attribute.KeyValue, skip func(*Connection) bool, pending *PendingWrites) {

	for _, conn := range connections {
		if skip != nil && skip(conn) {
			logc.Debugf(ctx, "%s: skipped user_id=%d device_id=%s", op, conn.Identity.UserID, conn.Identity.DeviceID)
			continue
		}

		write, err := conn.enqueueFrame(ctx, frame, attrs, false)
		if err != nil {
			logc.Errorf(ctx, "%s: failed to queue frame for user_id=%d device_id=%s: %v",
				op, conn.Identity.UserID, conn.Identity.DeviceID, err)
			pending.RecordEnqueueError(err)

			continue
		}

		pending.Add(write)
	}
}

// await waits for the writes in pending and applies the delivery policy: a
// delivery is a failure only when every attempted write failed. Partial
// failures stay per-connection, because retrying would duplicate frames on
// the devices that already received the payload, and having no local
// connection is not a failure at all. timeout > 0 bounds the wait; writes
// still in flight then are left to the connection writers and reported.
func (s *GatewayServer) await(ctx context.Context, op string, pending *PendingWrites, timeout time.Duration) (written, inflight int32, err error) {
	waitCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	written, failed, inflight, lastErr := pending.Wait(waitCtx, op)
	if inflight > 0 {
		logc.Alert(ctx, fmt.Sprintf("%s: %d of %d writes still in flight after %v, leaving them to the connection writers", op, inflight, pending.Len(), timeout))
	}

	if failed > 0 {
		logc.Errorf(ctx, "%s: %d of %d writes failed (last error: %v)", op, failed, pending.Len(), lastErr)
	}

	if err := deliveryError(written, lastErr); err != nil {
		return 0, inflight, err
	}

	return written, inflight, nil
}

// Await waits for the writes a fan-out queued into pending and applies the
// delivery policy (see await). It is the wait half of EnqueueLocal*; the
// push consumer queues a whole batch before calling it once.
func (s *GatewayServer) Await(ctx context.Context, op string, pending *PendingWrites, timeout time.Duration) (written, inflight int32, err error) {
	return s.await(ctx, op, pending, timeout)
}

// pushTo queues payload as frameType for every connection and waits for all
// of the writes at once.
func (s *GatewayServer) pushTo(ctx context.Context, op string, connections []*Connection, frameType wspb.FrameType, payload proto.Message, skip func(*Connection) bool) (int32, error) {
	payloadBytes, err := EncodePayload(payload)
	if err != nil {
		return 0, fmt.Errorf("encode payload: %w", err)
	}

	var pending PendingWrites
	s.enqueueEach(ctx, op, connections, BuildFrame(frameType, 0, payloadBytes), payloadSpanAttributes(payload), skip, &pending)
	written, _, err := s.await(ctx, op, &pending, 0)

	return written, err
}

// deliveryError keeps the retry decision in one place: a delivery is a failure
// only when every attempted write failed. Partial failures stay per-connection,
// because retrying would duplicate frames on the devices that already received
// the payload, and having no local connection is not a failure at all.
func deliveryError(written int32, err error) error {
	if written == 0 && err != nil {
		return err
	}

	return nil
}

func (s *GatewayServer) deliver(ctx context.Context, op string, connections []*Connection, frameType wspb.FrameType, payload proto.Message, skip func(*Connection) bool) (int32, error) {
	if len(connections) == 0 {
		logc.Debugf(ctx, "%s: no local connections", op)
		return 0, nil
	}

	written, err := s.pushTo(ctx, op, connections, frameType, payload, skip)
	if err != nil {
		return 0, err
	}

	return written, nil
}

// pushFailed converts a delivery failure into the gRPC status error every push
// RPC returns; the response's Success field is not a failure channel.
func pushFailed(op string, err error) error {
	return status.Errorf(codes.Unavailable, "%s: %v", op, err)
}

// PushMessage delivers a chat message to all connections of the target user on this gateway node.
func (s *GatewayServer) PushMessage(ctx context.Context, req *pb.PushMessageReq) (*pb.PushMessageResp, error) {
	if req.TargetUserId == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "target_user_id is required")
	}

	_, err := s.deliver(ctx, "PushMessage", s.manager.GetByUserID(req.TargetUserId),
		wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, pushMessagePayload(req), func(conn *Connection) bool {
			return skipsSource(req.SenderId, req.GetSourceDeviceId(), conn)
		})
	if err != nil {
		return nil, pushFailed("PushMessage", err)
	}

	return &pb.PushMessageResp{Success: true}, nil
}

// DeliverLocal pushes a single-target message to the connections this node
// holds for req.TargetUserId, with the same retry policy as deliver.
func (s *GatewayServer) DeliverLocal(ctx context.Context, req *pb.PushMessageReq) error {
	var pending PendingWrites
	if err := s.EnqueueLocal(ctx, req, &pending); err != nil {
		return err
	}

	_, _, err := s.await(ctx, "PushMessage", &pending, 0)

	return err
}

// EnqueueLocal queues req for the target user's local connections and hands
// the in-flight writes to pending; call Await to collect the outcome. When
// core fans out a message back to the sender for multi-device sync, only the
// original source device is skipped; the user's other devices still get it.
func (s *GatewayServer) EnqueueLocal(ctx context.Context, req *pb.PushMessageReq, pending *PendingWrites) error {
	payloadBytes, err := EncodePayload(pushMessagePayload(req))
	if err != nil {
		return fmt.Errorf("encode push payload: %w", err)
	}

	attrs := payloadSpanAttributes(pushMessagePayload(req))
	skip := func(conn *Connection) bool { return skipsSource(req.SenderId, req.GetSourceDeviceId(), conn) }
	s.enqueueEach(ctx, "PushMessage", s.manager.GetByUserID(req.TargetUserId), BuildFrame(wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, 0, payloadBytes), attrs, skip, pending)

	return nil
}

// DeliverLocalMembers fans one conversation event out to the members this node
// holds connections for, encoding the frame once for every member. It follows
// deliver's retry policy.
func (s *GatewayServer) DeliverLocalMembers(ctx context.Context, base *pb.PushMessageReq, memberIDs []int64) error {
	var pending PendingWrites
	if err := s.EnqueueLocalMembers(ctx, base, memberIDs, &pending); err != nil {
		return err
	}

	_, _, err := s.await(ctx, "PushMessage", &pending, 0)

	return err
}

// EnqueueLocalMembers queues base for every local connection of memberIDs and
// hands the in-flight writes to pending. The connections are looked up in one
// pass and every writer runs in parallel; call Await to collect the outcome.
func (s *GatewayServer) EnqueueLocalMembers(ctx context.Context, base *pb.PushMessageReq, memberIDs []int64, pending *PendingWrites) error {
	payloadBytes, err := EncodePayload(pushMessagePayload(base))
	if err != nil {
		return fmt.Errorf("encode push payload: %w", err)
	}

	attrs := payloadSpanAttributes(pushMessagePayload(base))
	skip := func(conn *Connection) bool { return skipsSource(base.SenderId, base.GetSourceDeviceId(), conn) }
	s.enqueueEach(ctx, "PushMessage", s.manager.GetByUserIDs(memberIDs), BuildFrame(wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, 0, payloadBytes), attrs, skip, pending)

	return nil
}

func pushMessagePayload(req *pb.PushMessageReq) *wspb.PushMessagePayload {
	payload := &wspb.PushMessagePayload{
		MessageId:        req.MessageId,
		ConversationId:   req.ConversationId,
		MessageType:      req.MessageType,
		Content:          req.Content,
		SenderId:         req.SenderId,
		SentAt:           req.SentAt,
		ConversationType: req.ConversationType,
		ClientMsgId:      req.ClientMsgId,
		IsSystem:         req.GetIsSystem(),
		Mentions:         req.GetMentions(),
		OriginTraceId:    req.GetOriginTraceId(),
	}
	if req.GetSenderInfo() != nil {
		payload.SenderInfo = &wspb.SenderInfo{
			Name:  req.GetSenderInfo().GetName(),
			Email: req.GetSenderInfo().GetEmail(),
		}
	}

	return payload
}

// skipsSource reports whether conn is the device that sent the message. That
// device already holds the message and is not written to; the user's other
// devices still receive the frame for multi-device sync.
func skipsSource(senderID int64, sourceDeviceID string, conn *Connection) bool {
	return senderID != 0 &&
		senderID == conn.Identity.UserID &&
		sourceDeviceID != "" &&
		conn.Identity.DeviceID == sourceDeviceID
}

// DeliverLocalCursor fans a timeline cursor out to the members this node holds
// connections for, encoding the frame once for every member. It is the
// large-group counterpart of DeliverLocalMembers: the body is not pushed, the
// recipients pull it with the cursor. The sending device is skipped because it
// already holds the message; its cursor advances on the next cursor frame or
// timeline read.
func (s *GatewayServer) DeliverLocalCursor(ctx context.Context, payload *wspb.PushTimelineCursorPayload, memberIDs []int64, senderID int64, sourceDeviceID string) error {
	var pending PendingWrites
	if err := s.EnqueueLocalCursor(ctx, payload, memberIDs, senderID, sourceDeviceID, &pending); err != nil {
		return err
	}

	_, _, err := s.await(ctx, "PushTimelineCursor", &pending, 0)

	return err
}

// EnqueueLocalCursor queues payload for every local connection of memberIDs
// and hands the in-flight writes to pending; call Await to collect the outcome.
func (s *GatewayServer) EnqueueLocalCursor(ctx context.Context, payload *wspb.PushTimelineCursorPayload, memberIDs []int64, senderID int64, sourceDeviceID string, pending *PendingWrites) error {
	payloadBytes, err := EncodePayload(payload)
	if err != nil {
		return fmt.Errorf("encode timeline cursor payload: %w", err)
	}

	attrs := payloadSpanAttributes(payload)
	skip := func(conn *Connection) bool { return skipsSource(senderID, sourceDeviceID, conn) }
	s.enqueueEach(ctx, "PushTimelineCursor", s.manager.GetByUserIDs(memberIDs), BuildFrame(wspb.FrameType_FRAME_TYPE_PUSH_TIMELINE_CURSOR, 0, payloadBytes), attrs, skip, pending)

	return nil
}

// PushTyping delivers a typing notice to all connections of the target user on this gateway node.
func (s *GatewayServer) PushTyping(ctx context.Context, req *pb.PushTypingReq) (*pb.PushTypingResp, error) {
	if req.TargetUserId == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "target_user_id is required")
	}

	payload := &wspb.PushTypingPayload{
		UserId:         req.FromUserId,
		ConversationId: req.ConversationId,
	}

	if _, err := s.deliver(ctx, "PushTyping", s.manager.GetByUserID(req.TargetUserId),
		wspb.FrameType_FRAME_TYPE_PUSH_TYPING, payload, nil); err != nil {
		return nil, pushFailed("PushTyping", err)
	}

	return &pb.PushTypingResp{Success: true}, nil
}

// PushPresence delivers a presence update to all connections of the target user.
func (s *GatewayServer) PushPresence(ctx context.Context, req *pb.PushPresenceReq) (*pb.PushPresenceResp, error) {
	if req.TargetUserId == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "target_user_id is required")
	}

	// user_id names the subject of the update; target_user_id is the only
	// routing field.
	payload := &wspb.PushPresencePayload{
		UserId:    req.UserId,
		Status:    req.Status,
		UpdatedAt: req.UpdatedAt,
	}

	if _, err := s.deliver(ctx, "PushPresence", s.manager.GetByUserID(req.TargetUserId),
		wspb.FrameType_FRAME_TYPE_PUSH_PRESENCE, payload, nil); err != nil {
		return nil, pushFailed("PushPresence", err)
	}

	return &pb.PushPresenceResp{Success: true}, nil
}

// PushReadReceipt delivers a read receipt update to all connections of the target user on this gateway node.
func (s *GatewayServer) PushReadReceipt(ctx context.Context, req *pb.PushReadReceiptReq) (*pb.PushReadReceiptResp, error) {
	if req.TargetUserId == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "target_user_id is required")
	}

	payload := &wspb.PushReadReceiptPayload{
		ConversationId:    req.ConversationId,
		UserId:            req.FromUserId,
		LastReadMessageId: req.LastReadMessageId,
		UpdatedAt:         req.UpdatedAt,
	}

	if _, err := s.deliver(ctx, "PushReadReceipt", s.manager.GetByUserID(req.TargetUserId),
		wspb.FrameType_FRAME_TYPE_PUSH_READ_RECEIPT, payload, nil); err != nil {
		return nil, pushFailed("PushReadReceipt", err)
	}

	return &pb.PushReadReceiptResp{Success: true}, nil
}

// PushFriendApplication delivers a friend application to all connections of the target user on this gateway node.
func (s *GatewayServer) PushFriendApplication(ctx context.Context, req *pb.PushFriendApplicationReq) (*pb.PushFriendApplicationResp, error) {
	if req.TargetUserId == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "target_user_id is required")
	}

	payload := &wspb.PushFriendApplicationPayload{
		UserId:    req.UserId,
		FriendId:  req.FriendId,
		Status:    req.Status,
		CreatedAt: req.CreatedAt,
		UpdatedAt: req.UpdatedAt,
	}

	if _, err := s.deliver(ctx, "PushFriendApplication", s.manager.GetByUserID(req.TargetUserId),
		wspb.FrameType_FRAME_TYPE_PUSH_FRIEND_APPLICATION, payload, nil); err != nil {
		return nil, pushFailed("PushFriendApplication", err)
	}

	return &pb.PushFriendApplicationResp{Success: true}, nil
}

// PushNotification delivers a system notification to the target user. When
// target_user_id == 0 it is broadcast to every connection on this node.
func (s *GatewayServer) PushNotification(ctx context.Context, req *pb.PushNotificationReq) (*pb.PushNotificationResp, error) {
	payload := &wspb.PushNotificationPayload{
		NotificationType: req.NotificationType,
		Title:            req.Title,
		Body:             req.Body,
		RelatedId:        req.RelatedId,
	}

	var connections []*Connection
	if req.TargetUserId == 0 {
		connections = s.manager.All()
	} else {
		connections = s.manager.GetByUserID(req.TargetUserId)
	}

	affected, err := s.deliver(ctx, "PushNotification", connections,
		wspb.FrameType_FRAME_TYPE_PUSH_NOTIFICATION, payload, nil)
	if err != nil {
		return nil, pushFailed("PushNotification", err)
	}

	return &pb.PushNotificationResp{Success: true, AffectedCount: affected}, nil
}

// KickUser closes connections for a user, optionally filtered by device.
func (s *GatewayServer) KickUser(ctx context.Context, req *pb.KickUserReq) (*pb.KickUserResp, error) {
	if req.UserId == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "user_id is required")
	}

	var kicked int32

	s.manager.ForEachUser(req.UserId, func(conn *Connection) {
		if req.DeviceId != "" && conn.Identity.DeviceID != req.DeviceId {
			return
		}

		if conn.Conn != nil {
			reason := req.Reason
			if reason == "" {
				reason = "kicked by server"
			}

			_ = conn.Conn.Close(websocket.StatusPolicyViolation, reason)
		}

		if conn.Cancel != nil {
			conn.Cancel()
		}

		kicked++

		logc.Infof(ctx, "KickUser: kicked user_id=%d device_id=%s reason=%q",
			conn.Identity.UserID, conn.Identity.DeviceID, req.Reason)
	})

	return &pb.KickUserResp{KickedCount: kicked}, nil
}

// DrainNotify sends a RECONNECT frame to all connections and closes them after the drain timeout.
func (s *GatewayServer) DrainNotify(ctx context.Context, req *pb.DrainNotifyReq) (*pb.DrainNotifyResp, error) {
	if req.DrainTimeoutMs <= 0 {
		return nil, status.Errorf(codes.InvalidArgument, "drain_timeout_ms must be positive")
	}

	// Build ReconnectPayload.
	payload := &wspb.ReconnectPayload{
		ReconnectDelayMs: req.DrainTimeoutMs,
		GatewayNodeId:    req.GatewayNodeId,
	}

	connections := s.manager.All()

	var affected int32

	for _, conn := range connections {
		// Send RECONNECT frame first. A connection that cannot be written is
		// already broken, but it still has to be closed: schedule the shutdown
		// either way so the drain does not leave half-dead sockets behind.
		if err := conn.WriteFrame(ctx, wspb.FrameType_FRAME_TYPE_RECONNECT, payload); err != nil {
			logc.Alert(ctx, fmt.Sprintf("DrainNotify: failed to send reconnect to user_id=%d device_id=%s: %v", conn.Identity.UserID, conn.Identity.DeviceID, err))
		}

		// Schedule close after drain timeout.
		go func(c *Connection, timeoutMs int64) {
			time.Sleep(time.Duration(timeoutMs) * time.Millisecond)

			if c.Conn != nil {
				_ = c.Conn.Close(websocket.StatusNormalClosure, "drain timeout")
			}

			if c.Cancel != nil {
				c.Cancel()
			}
		}(conn, req.DrainTimeoutMs)

		affected++
	}

	logc.Infof(ctx, "DrainNotify: sent reconnect to %d connections, will close after %dms",
		affected, req.DrainTimeoutMs)

	return &pb.DrainNotifyResp{AffectedCount: affected}, nil
}

// WriteFrame encodes payload as frameType and queues it for the connection
// writer, which owns the ws.write_frame span and assigns the server seq.
func (c *Connection) WriteFrame(ctx context.Context, frameType wspb.FrameType, payload proto.Message) error {
	if c.Conn == nil {
		return fmt.Errorf("connection is nil")
	}

	payloadBytes, err := EncodePayload(payload)
	if err != nil {
		return fmt.Errorf("encode payload: %w", err)
	}

	return c.WriteEncodedFrame(ctx, BuildFrame(frameType, 0, payloadBytes))
}

// WriteEncodedFrame queues an already-built WsFrame for the connection writer.
// The per-connection writer goroutine is the only WebSocket writer. It assigns
// a positive server seq when frame.Seq is 0 and writes frames in queue order.
// 写出成功后，可重放帧会被记入 pending 队列用于心跳补发。
func (c *Connection) WriteEncodedFrame(ctx context.Context, frame *wspb.WsFrame) error {
	return c.writeEncodedFrame(ctx, frame, FrameSpanAttributes(frame), false)
}

// WriteEncodedFrameAttrs is WriteEncodedFrame with the span attributes
// computed by the caller, so a handler can attach its frame correlation
// attributes without a second payload decode.
func (c *Connection) WriteEncodedFrameAttrs(ctx context.Context, frame *wspb.WsFrame, attrs []attribute.KeyValue) error {
	return c.writeEncodedFrame(ctx, frame, attrs, false)
}

// WriteEncodedFrameNoReplay 与 WriteEncodedFrame 一致，但不将帧记入 pending 队列。
// 仅用于心跳触发的重放路径，避免重复追加造成无限增长。
func (c *Connection) WriteEncodedFrameNoReplay(ctx context.Context, frame *wspb.WsFrame) error {
	return c.writeEncodedFrame(ctx, frame, FrameSpanAttributes(frame), true)
}

func (c *Connection) writeEncodedFrame(ctx context.Context, frame *wspb.WsFrame, attrs []attribute.KeyValue, skipReplay bool) error {
	write, err := c.enqueueFrame(ctx, frame, attrs, skipReplay)
	if err != nil {
		return err
	}

	return write.Wait(ctx)
}
