package wshandler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/fanout"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/membership"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/ws"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	pb "github.com/hellopoisonx/aim/shared/proto/ws/pb"

	"github.com/coder/websocket"
	"github.com/zeromicro/go-zero/core/logc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// handleTyping publishes a typing notice for fan-out by core.
func (h *WsHandler) handleTyping(ctx context.Context, conn *websocket.Conn, frame *pb.WsFrame) error {
	ctx, span := startSpan(ctx, "ws.handle_typing")
	defer span.End()

	payload, err := ws.DecodePayload(frame)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	typingPayload, ok := payload.(*pb.TypingPayload)
	if !ok {
		return errors.New("invalid typing payload")
	}

	identity, ok := authctx.IdentityFromContext(ctx)
	if !ok {
		return errors.New("no identity in context")
	}

	span.SetAttributes(
		attribute.Int64("ws.user_id", identity.UserID),
		attribute.Int64("ws.conversation_id", typingPayload.GetConversationId()),
	)

	if h.srv.LogicConversationClient == nil {
		return h.writeErrorAck(ctx, conn, frame.GetSeq(), "", pb.AckStatus_ACK_STATUS_RETRYABLE, errorx.CodeInternal, "logic unavailable")
	}

	memberCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	if err := membership.RequireMember(memberCtx, h.srv.LogicConversationClient, typingPayload.GetConversationId(), identity.UserID, membership.ActorUser); err != nil {
		var codeErr *errorx.CodeError
		if !errors.As(err, &codeErr) {
			return h.writeErrorAck(ctx, conn, frame.GetSeq(), "", pb.AckStatus_ACK_STATUS_RETRYABLE, errorx.CodeInternal, "internal error")
		}

		return h.writeErrorAck(ctx, conn, frame.GetSeq(), "", ackStatusForCode(codeErr.Code), codeErr.Code, codeErr.Message)
	}

	// Publish via TypingPublisher (non-blocking best-effort; typing is transient).
	if h.srv.TypingPub != nil {
		if err := h.srv.TypingPub.PublishTyping(ctx, identity.UserID, typingPayload.GetConversationId()); err != nil {
			logc.Alert(ctx, fmt.Sprintf("failed to publish typing event: %v", err))
		}
	}

	// Also fan out to local gateway connections immediately. The broker/core fan-out remains
	// the cross-node path, while this local best-effort push avoids transient UI
	// stalls when the consumer group is starting or a topic is not ready yet.
	fanout.Typing(ctx, h.srv, identity.UserID, typingPayload.GetConversationId())

	return nil
}

// handleReadReceipt upserts the caller's last-read cursor via logic and publishes
// a fan-out event so other conversation members can be notified.
//
// A SERVER_ACK is sent reflecting the upsert result. The fan-out push is
// best-effort and does not block the ack.
func (h *WsHandler) handleReadReceipt(ctx context.Context, conn *websocket.Conn, frame *pb.WsFrame) error {
	ctx, span := startSpan(ctx, "ws.handle_read_receipt")
	defer span.End()

	payload, err := ws.DecodePayload(frame)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	receiptPayload, ok := payload.(*pb.ReadReceiptPayload)
	if !ok {
		return errors.New("invalid read receipt payload")
	}

	identity, ok := authctx.IdentityFromContext(ctx)
	if !ok {
		return h.writeAuthErrorAck(ctx, conn, span, frame, "")
	}

	span.SetAttributes(
		attribute.Int64("ws.user_id", identity.UserID),
		attribute.Int64("ws.conversation_id", receiptPayload.GetConversationId()),
		attribute.Int64("ws.last_read_message_id", receiptPayload.GetLastReadMessageId()),
	)

	if h.srv.LogicConversationClient == nil {
		return h.writeErrorAck(ctx, conn, frame.GetSeq(), "", pb.AckStatus_ACK_STATUS_RETRYABLE, errorx.CodeInternal, "logic unavailable")
	}

	upsertCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	resp, err := h.srv.LogicConversationClient.UpdateReadReceipt(upsertCtx, &logicpb.UpdateReadReceiptReq{
		ConversationId:    receiptPayload.GetConversationId(),
		UserId:            identity.UserID,
		LastReadMessageId: receiptPayload.GetLastReadMessageId(),
	})
	if err != nil {
		codeErr := errorx.FromGRPCError(err)
		if codeErr == nil {
			return h.writeErrorAck(ctx, conn, frame.GetSeq(), "", pb.AckStatus_ACK_STATUS_RETRYABLE, errorx.CodeInternal, "internal error")
		}

		return h.writeErrorAck(ctx, conn, frame.GetSeq(), "", ackStatusForCode(codeErr.Code), codeErr.Code, codeErr.Message)
	}

	// Best-effort fan-out: publish the read receipt event for downstream consumers.
	if h.srv.ReadReceiptPub != nil {
		if err := h.srv.ReadReceiptPub.PublishReadReceipt(ctx, identity.UserID,
			receiptPayload.GetConversationId(),
			resp.GetReadState().GetLastReadMessageId(),
			resp.GetReadState().GetUpdatedAt()); err != nil {
			logc.Alert(ctx, fmt.Sprintf("failed to publish read receipt event: %v", err))
		}
	}

	// Local immediate push keeps the active Desktop peer in sync even before the
	// broker/core fan-out loop catches up. Cross-node delivery still goes through
	// the published event above. Run it independently so read-receipt ACK latency only
	// depends on the durable cursor update.
	fanout.ReadReceipt(ctx, h.srv, identity.UserID, receiptPayload.GetConversationId(), resp.GetReadState().GetLastReadMessageId(), resp.GetReadState().GetUpdatedAt())

	ackFrame, err := ws.NewServerAck(frame.GetSeq(), "", 0)
	if err != nil {
		return err
	}

	return h.writeFrame(ctx, conn, ackFrame)
}

func (h *WsHandler) handleFocusConversation(ctx context.Context, frame *pb.WsFrame) error {
	ctx, span := startSpan(ctx, "ws.handle_focus_conversation")
	defer span.End()

	payload, err := ws.DecodePayload(frame)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	focusPayload, ok := payload.(*pb.FocusConversationPayload)
	if !ok {
		return errors.New("invalid focus payload")
	}

	identity, ok := authctx.IdentityFromContext(ctx)
	if !ok {
		return errors.New("no identity in context")
	}

	span.SetAttributes(
		attribute.Int64("ws.user_id", identity.UserID),
		attribute.Int64("ws.conversation_id", focusPayload.GetConversationId()),
	)

	h.manager.RecordFocus(ctx, identity, focusPayload.GetConversationId())

	return nil
}
