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

const connectionWriteQueueSize = 64

var errConnectionWriterClosed = errors.New("connection writer closed")

type writeRequest struct {
	ctx        context.Context
	frame      *wspb.WsFrame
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
			err := c.writeQueuedFrame(req.ctx, req.frame)
			if err == nil && !req.skipReplay {
				c.recordReplay(req.frame)
			}
			req.complete(err)
		}
	}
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

func (c *Connection) writeQueuedFrame(ctx context.Context, frame *wspb.WsFrame) error {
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

	if frame.GetSeq() == 0 {
		frame.Seq = c.nextServerSeq()
		// 服务端 seq 只有写出前才由 writer goroutine 分配，这里补写到调用方的
		// ws.write_frame span，便于用客户端 ACK 的 ws.ack_seq 反查对应帧来源。
		if span := trace.SpanFromContext(ctx); span.IsRecording() {
			span.SetAttributes(attribute.Int64("ws.frame_seq", frame.Seq))
		}
	}

	StampTraceID(ctx, frame)

	data, err := EncodeFrame(frame)
	if err != nil {
		return fmt.Errorf("encode frame: %w", err)
	}

	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	return c.Conn.Write(writeCtx, websocket.MessageBinary, data)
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

// writeEach runs write against every connection, skipping those for which skip
// returns true. Failures are logged and stay per-connection: the last one is
// returned so each caller keeps its own success/failure response shape.
func writeEach(ctx context.Context, op string, connections []*Connection, skip func(*Connection) bool, write func(context.Context, *Connection) error) (int32, error) {
	var (
		written  int32
		writeErr error
	)

	for _, conn := range connections {
		if skip != nil && skip(conn) {
			logc.Debugf(ctx, "%s: skipped user_id=%d device_id=%s", op, conn.Identity.UserID, conn.Identity.DeviceID)
			continue
		}

		if err := write(ctx, conn); err != nil {
			logc.Errorf(ctx, "%s: failed to write to user_id=%d device_id=%s: %v",
				op, conn.Identity.UserID, conn.Identity.DeviceID, err)
			writeErr = err
			continue
		}

		written++
	}

	return written, writeErr
}

func (s *GatewayServer) pushTo(ctx context.Context, op string, connections []*Connection, frameType wspb.FrameType, payload proto.Message, skip func(*Connection) bool) (int32, error) {
	return writeEach(ctx, op, connections, skip, func(ctx context.Context, conn *Connection) error {
		return conn.WriteFrame(ctx, frameType, payload)
	})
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
	if err := deliveryError(written, err); err != nil {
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
	// When core fans out a message back to the sender for multi-device sync, skip
	// only the original source device; the user's other devices still get it.
	_, err := s.deliver(ctx, "PushMessage", s.manager.GetByUserID(req.TargetUserId),
		wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, pushMessagePayload(req), func(conn *Connection) bool {
			return skipsSource(req.SenderId, req.GetSourceDeviceId(), conn)
		})

	return err
}

// DeliverLocalMembers fans one conversation event out to the members this node
// holds connections for, encoding the frame once for every member. It follows
// deliver's retry policy.
func (s *GatewayServer) DeliverLocalMembers(ctx context.Context, base *pb.PushMessageReq, memberIDs []int64) error {
	payloadBytes, err := EncodePayload(pushMessagePayload(base))
	if err != nil {
		return fmt.Errorf("encode push payload: %w", err)
	}

	frame := BuildFrame(wspb.FrameType_FRAME_TYPE_PUSH_MESSAGE, 0, payloadBytes)
	attrs := payloadSpanAttributes(pushMessagePayload(base))
	skip := func(conn *Connection) bool { return skipsSource(base.SenderId, base.GetSourceDeviceId(), conn) }
	write := func(ctx context.Context, conn *Connection) error {
		return conn.writeEncodedFrameSpan(ctx, frame, attrs)
	}

	var written int32
	var writeErr error
	for _, memberID := range memberIDs {
		n, err := writeEach(ctx, "PushMessage", s.manager.GetByUserID(memberID), skip, write)
		written += n
		if err != nil {
			writeErr = err
		}
	}

	return deliveryError(written, writeErr)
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
	payloadBytes, err := EncodePayload(payload)
	if err != nil {
		return fmt.Errorf("encode timeline cursor payload: %w", err)
	}

	frame := BuildFrame(wspb.FrameType_FRAME_TYPE_PUSH_TIMELINE_CURSOR, 0, payloadBytes)
	attrs := payloadSpanAttributes(payload)
	skip := func(conn *Connection) bool { return skipsSource(senderID, sourceDeviceID, conn) }
	write := func(ctx context.Context, conn *Connection) error {
		return conn.writeEncodedFrameSpan(ctx, frame, attrs)
	}

	var written int32
	var writeErr error
	for _, memberID := range memberIDs {
		n, err := writeEach(ctx, "PushTimelineCursor", s.manager.GetByUserID(memberID), skip, write)
		written += n
		if err != nil {
			writeErr = err
		}
	}

	return deliveryError(written, writeErr)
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

// WriteFrame writes a WsFrame to the connection with a 5s timeout.
func (c *Connection) WriteFrame(ctx context.Context, frameType wspb.FrameType, payload proto.Message) error {
	if c.Conn == nil {
		return fmt.Errorf("connection is nil")
	}

	tracer := otel.Tracer("github.com/hellopoisonx/aim/app/gateway/api")
	spanAttrs := make([]attribute.KeyValue, 0, 5)
	spanAttrs = append(spanAttrs,
		attribute.String("ws.frame_type", frameType.String()),
		attribute.String("ws.connection_id", c.ID),
	)
	spanAttrs = append(spanAttrs, payloadSpanAttributes(payload)...)

	ctx, span := tracer.Start(ctx, "ws.write_frame",
		trace.WithAttributes(spanAttrs...),
		trace.WithSpanKind(trace.SpanKindInternal),
	)
	defer span.End()

	payloadBytes, err := EncodePayload(payload)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, err.Error())
		return fmt.Errorf("encode payload: %w", err)
	}

	wsframe := BuildFrame(frameType, 0, payloadBytes)
	if err := c.WriteEncodedFrame(ctx, wsframe); err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, err.Error())

		return err
	}

	return nil
}

// WriteEncodedFrame queues an already-built WsFrame for the connection writer.
// The per-connection writer goroutine is the only WebSocket writer. It assigns
// a positive server seq when frame.Seq is 0 and writes frames in queue order.
// 写出成功后，可重放帧会被记入 pending 队列用于心跳补发。
func (c *Connection) WriteEncodedFrame(ctx context.Context, frame *wspb.WsFrame) error {
	return c.writeEncodedFrame(ctx, frame, false)
}

// WriteEncodedFrameNoReplay 与 WriteEncodedFrame 一致，但不将帧记入 pending 队列。
// 仅用于心跳触发的重放路径，避免重复追加造成无限增长。
func (c *Connection) WriteEncodedFrameNoReplay(ctx context.Context, frame *wspb.WsFrame) error {
	return c.writeEncodedFrame(ctx, frame, true)
}

// writeEncodedFrameSpan wraps a pre-encoded fan-out frame write in a
// ws.write_frame span carrying the connection and payload identity attributes.
// attrs is computed once by the fan-out caller and reused for every connection.
func (c *Connection) writeEncodedFrameSpan(ctx context.Context, frame *wspb.WsFrame, attrs []attribute.KeyValue) error {
	spanAttrs := make([]attribute.KeyValue, 0, len(attrs)+2)
	spanAttrs = append(spanAttrs,
		attribute.String("ws.frame_type", frame.GetType().String()),
		attribute.String("ws.connection_id", c.ID),
	)
	spanAttrs = append(spanAttrs, attrs...)

	ctx, span := otel.Tracer("github.com/hellopoisonx/aim/app/gateway/api").Start(ctx, "ws.write_frame",
		trace.WithAttributes(spanAttrs...),
		trace.WithSpanKind(trace.SpanKindInternal),
	)
	defer span.End()

	if err := c.WriteEncodedFrame(ctx, frame); err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, err.Error())
		return err
	}

	return nil
}

func (c *Connection) writeEncodedFrame(ctx context.Context, frame *wspb.WsFrame, skipReplay bool) error {
	if ctx == nil {
		ctx = context.Background()
	}

	if c.Conn == nil {
		return fmt.Errorf("connection is nil")
	}

	if frame == nil {
		return fmt.Errorf("frame is nil")
	}

	if c.writeCh == nil {
		cloned := proto.Clone(frame).(*wspb.WsFrame)
		err := c.writeQueuedFrame(ctx, cloned)
		if err == nil && !skipReplay {
			c.recordReplay(cloned)
		}
		return err
	}

	req := writeRequest{
		ctx:        ctx,
		frame:      proto.Clone(frame).(*wspb.WsFrame),
		result:     make(chan error, 1),
		skipReplay: skipReplay,
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.writerDone:
		return errConnectionWriterClosed
	case <-c.writerStop:
		return errConnectionWriterClosed
	case c.writeCh <- req:
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.writerDone:
		return errConnectionWriterClosed
	case err := <-req.result:
		return err
	}
}
