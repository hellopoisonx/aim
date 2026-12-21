package wshandler

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/ws"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	pb "github.com/hellopoisonx/aim/shared/proto/ws/pb"

	"github.com/coder/websocket"
	"github.com/zeromicro/go-zero/core/logc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Message-frame handling and SERVER_ACK construction.

func (h *WsHandler) handleSendMessage(ctx context.Context, conn *websocket.Conn, frame *pb.WsFrame) error {
	ctx, span := startSpan(ctx, "ws.handle_send_message")
	defer span.End()

	// Decode payload first (before any connection writes)
	payload, err := ws.DecodePayload(frame)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	sendPayload, ok := payload.(*pb.SendMessagePayload)
	if !ok {
		return errors.New("invalid send message payload")
	}

	// Extract identity from context
	identity, ok := authctx.IdentityFromContext(ctx)
	if !ok {
		return h.writeAuthErrorAck(ctx, conn, span, frame, sendPayload.GetClientMsgId())
	}

	// Per-(device_id, user_id) sliding-window rate limit. Mirrors the REST
	// RateLimitMiddleware; a nil store disables the limiter (e.g. when
	// RateLimitQuota.MaxRequests <= 0).
	//
	// The WS path shares ServiceContext.RateLimitQuota with the REST rate
	// limit declared in gateway.api (`@server (middleware: Auth,RateLimit)`).
	// A single bucket is intentional: the WS write-message path is the only
	// opcode currently throttled (typing/read_receipt/heartbeat/ack are
	// connection-local and intentionally unlimited). Bot traffic is routed
	// through ServiceContext.BotRateLimitQuota on the REST side only.
	if h.srv.RateLimitQuota != nil {
		allowed, _, err := h.srv.RateLimitQuota.AllowPair(ctx, identity.DeviceID, strconv.FormatInt(identity.UserID, 10))
		if err != nil {
			logc.Alert(ctx, fmt.Sprintf("ws send rate limit check failed for user=%d device=%q: %v", identity.UserID, identity.DeviceID, err))
		} else if !allowed {
			codeErr := errorx.NewCodeError(errorx.CodeRateLimit, "rate limit")
			span.RecordError(codeErr)
			span.SetStatus(codes.Error, codeErr.Message)
			return h.writeErrorAck(ctx, conn, frame.GetSeq(), sendPayload.GetClientMsgId(), pb.AckStatus_ACK_STATUS_REJECTED, codeErr.Code, codeErr.Message)
		}
	}

	span.SetAttributes(
		attribute.Int64("ws.user_id", identity.UserID),
		attribute.String("ws.device_id", identity.DeviceID),
		attribute.Int64("ws.conversation_id", sendPayload.GetConversationId()),
		attribute.String("ws.message_type", sendPayload.GetMessageType()),
		attribute.String("ws.client_msg_id", sendPayload.GetClientMsgId()),
	)

	if h.srv.MessageClient == nil {
		return h.writeErrorAck(ctx, conn, frame.GetSeq(), sendPayload.GetClientMsgId(), pb.AckStatus_ACK_STATUS_RETRYABLE, errorx.CodeInternal, "logic unavailable")
	}

	req := &logicpb.IngestMessageReq{
		SenderId:       identity.UserID,
		DeviceId:       identity.DeviceID,
		ConversationId: sendPayload.GetConversationId(),
		MessageType:    sendPayload.GetMessageType(),
		Content:        sendPayload.GetContent(),
		ClientMsgId:    sendPayload.GetClientMsgId(),
		Mentions:       sendPayload.GetMentions(),
	}

	ingestCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	resp, err := h.srv.MessageClient.IngestMessage(ingestCtx, req)
	if resp != nil && resp.GetMessageId() != 0 {
		span.SetAttributes(attribute.Int64("ws.message_id", resp.GetMessageId()))
	}

	// Map result to SERVER_ACK
	return h.writeFrame(ctx, conn, mapIngestToAck(frame.GetSeq(), sendPayload.GetClientMsgId(), 0, resp, err))
}

// writeErrorAck writes a SERVER_ACK with error info. Returns nil if conn is nil (test mode).
func (h *WsHandler) writeErrorAck(ctx context.Context, conn *websocket.Conn, ackSeq int64, clientMsgID string, status pb.AckStatus, code int, msg string) error {
	if conn == nil {
		return errors.New("connection nil")
	}

	if code < math.MinInt32 || code > math.MaxInt32 {
		return errorx.NewCodeError(errorx.CodeInternal, "ack code overflows int32")
	}

	ackFrame, err := ws.NewServerAckFrame(ws.ServerAck{
		AckSeq:      ackSeq,
		ClientMsgID: clientMsgID,
		Status:      status,
		Code:        int32(code),
		Msg:         msg,
	})
	if err != nil {
		return err
	}

	return h.writeFrame(ctx, conn, ackFrame)
}

// writeAuthErrorAck rejects a frame whose context carries no identity.
func (h *WsHandler) writeAuthErrorAck(ctx context.Context, conn *websocket.Conn, span trace.Span, frame *pb.WsFrame, clientMsgID string) error {
	codeErr := errorx.NewCodeError(errorx.CodeAuth, "no identity in context")
	span.RecordError(codeErr)
	span.SetStatus(codes.Error, codeErr.Message)

	return h.writeErrorAck(ctx, conn, frame.GetSeq(), clientMsgID, pb.AckStatus_ACK_STATUS_REJECTED, codeErr.Code, codeErr.Message)
}

func int32Code(code int) int32 {
	if code < math.MinInt32 || code > math.MaxInt32 {
		return int32(errorx.CodeInternal)
	}

	return int32(code) //nolint:gosec // bounded above before conversion.
}

// ACK mapping is decided by biz-code category (code/100), so sub-codes such as
// 40010 or 40110 are classified exactly like their parent category:
//   - nil error (success): ACK_STATUS_ACCEPTED, code=0, message_id from resp
//   - 400xx/401xx/403xx/404xx/409xx/429xx: ACK_STATUS_REJECTED (client fault,
//     retrying the same frame cannot succeed)
//   - 5xxxx and infrastructure/unknown codes: ACK_STATUS_RETRYABLE
func mapIngestToAck(ackSeq int64, clientMsgID string, seq int64, resp *logicpb.IngestMessageResp, err error) *pb.WsFrame {
	if err == nil {
		// Success
		ackFrame, _ := ws.NewServerAckFrame(ws.ServerAck{
			AckSeq:      ackSeq,
			ClientMsgID: clientMsgID,
			Seq:         seq,
			Status:      pb.AckStatus_ACK_STATUS_ACCEPTED,
			MessageID:   resp.GetMessageId(),
		})

		return ackFrame
	}

	// Extract CodeError from gRPC error
	codeErr := errorx.FromGRPCError(err)
	if codeErr == nil {
		// Non-gRPC error, treat as retryable
		ackFrame, _ := ws.NewServerAckFrame(ws.ServerAck{
			AckSeq:      ackSeq,
			ClientMsgID: clientMsgID,
			Seq:         seq,
			Status:      pb.AckStatus_ACK_STATUS_RETRYABLE,
			Code:        int32Code(errorx.CodeInternal),
			Msg:         "internal error",
		})

		return ackFrame
	}

	status := ackStatusForCode(codeErr.Code)

	ackFrame, _ := ws.NewServerAckFrame(ws.ServerAck{
		AckSeq:      ackSeq,
		ClientMsgID: clientMsgID,
		Seq:         seq,
		Status:      status,
		Code:        int32Code(codeErr.Code),
		Msg:         codeErr.Message,
	})

	return ackFrame
}

// ackStatusForCode classifies a biz code as a permanent client fault (REJECTED)
// or a transient failure worth retrying (RETRYABLE).
func ackStatusForCode(code int) pb.AckStatus {
	switch category := code / 100; {
	case category == 400 || category == 401 || category == 403 ||
		category == 404 || category == 409 || category == 429:
		return pb.AckStatus_ACK_STATUS_REJECTED
	case code == errorx.CodeInvalidCredentials, code == errorx.CodeTokenInvalid,
		code == errorx.CodeTokenExpired, code == errorx.CodeUserBanned,
		code == errorx.CodeUserNotFound, code == errorx.CodeUserExists:
		return pb.AckStatus_ACK_STATUS_REJECTED
	default:
		return pb.AckStatus_ACK_STATUS_RETRYABLE
	}
}
