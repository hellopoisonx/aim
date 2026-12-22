// Package mqs subscribes the gateway to the topics it delivers to clients.
package mqs

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/ws"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	gwpb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"
	wspb "github.com/hellopoisonx/aim/shared/proto/ws/pb"

	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/service"
	"go.opentelemetry.io/otel/attribute"
)

// Every node subscribes with a distinct group and filters the topic by its own
// node id tag, so core addresses each batch to exactly one node.
const pushConsumerGroupPrefix = "aim-gateway-push-"

// PushConsumer turns packed gateway push batches into local WebSocket writes.
type PushConsumer struct {
	svcCtx *svc.ServiceContext
}

func NewPushConsumer(svcCtx *svc.ServiceContext) *PushConsumer {
	return &PushConsumer{svcCtx: svcCtx}
}

func (c *PushConsumer) Consume(ctx context.Context, key string, value string) error {
	var batch events.GatewayPushBatch
	if err := json.Unmarshal([]byte(value), &batch); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable push batch key=%s: %v payload=%q", key, err, value))
		return nil
	}

	if batch.GatewayNodeID != c.svcCtx.Config.GatewayNodeID {
		logc.Alert(ctx, fmt.Sprintf("dropping push batch addressed to node %q on node %q (key=%s)", batch.GatewayNodeID, c.svcCtx.Config.GatewayNodeID, key))
		return nil
	}

	if len(batch.Events) == 0 {
		logc.Alert(ctx, fmt.Sprintf("dropping empty push batch for node %q (key=%s)", batch.GatewayNodeID, key))
		return nil
	}

	ctx = tracing.ExtractTraceContext(ctx, batch.Events[0].TraceContextFields)

	ctx, span := tracing.StartMQConsumerSpan(ctx, "gateway.rocketmq.push.consume")
	defer span.End()

	gateway := c.svcCtx.Gateway()
	if gateway == nil {
		logc.Alert(ctx, fmt.Sprintf("dropping push batch for node %q: gateway is not configured", batch.GatewayNodeID))
		return nil
	}

	// Queue every event of the batch before waiting on any of them, so the
	// connection writers of all recipients run in parallel instead of one
	// socket write at a time, and a batch that outlives the flush window
	// leaves the next one to coalesce behind it.
	var pending ws.PendingWrites
	for _, event := range batch.Events {
		if err := enqueuePushEvent(ctx, gateway, event, &pending); err != nil {
			span.RecordError(err)
			return err
		}
	}

	written, inflight, err := gateway.Await(ctx, "gateway.push", &pending, c.flushTimeout())
	span.SetAttributes(
		attribute.Int("gateway.push.frames", pending.Len()),
		attribute.Int("gateway.push.written", int(written)),
		attribute.Int("gateway.push.inflight", int(inflight)),
	)
	if err != nil {
		span.RecordError(err)
		return err
	}

	return nil
}

// flushTimeout bounds the wait for the frames of one batch to hit their
// sockets before the batch is acknowledged.
func (c *PushConsumer) flushTimeout() time.Duration {
	if c.svcCtx.Config.PushFlushTimeoutMs <= 0 {
		return 0
	}

	return time.Duration(c.svcCtx.Config.PushFlushTimeoutMs) * time.Millisecond
}

func enqueuePushEvent(ctx context.Context, gateway *ws.GatewayServer, event events.PushEvent, pending *ws.PendingWrites) error {
	originTraceID := event.OriginTraceID
	if originTraceID == "" {
		originTraceID = tracing.TraceIDFromContext(ctx)
	}

	req := &gwpb.PushMessageReq{
		MessageId:        event.MessageID,
		IsSystem:         event.IsSystem,
		ConversationId:   event.ConversationID,
		ConversationType: event.ConversationType,
		MessageType:      event.MessageType,
		Content:          event.Content,
		SenderId:         event.SenderID,
		SentAt:           event.SentAt,
		ClientMsgId:      event.ClientMsgID,
		Mentions:         event.Mentions,
		SourceDeviceId:   event.SourceDeviceID,
		OriginTraceId:    originTraceID,
	}
	if event.SenderInfo != nil {
		req.SenderInfo = &gwpb.SenderInfo{
			Name:  event.SenderInfo.Name,
			Email: event.SenderInfo.Email,
		}
	}

	switch {
	case event.TimelineCursor != 0 && event.TargetUserID == 0 && len(event.MemberIDs) > 0:
		return gateway.EnqueueLocalCursor(ctx, timelineCursorPayload(event, originTraceID), event.MemberIDs, event.SenderID, event.SourceDeviceID, pending)
	case event.TimelineCursor == 0 && event.TargetUserID != 0 && len(event.MemberIDs) == 0:
		req.TargetUserId = event.TargetUserID
		return gateway.EnqueueLocal(ctx, req, pending)
	case event.TimelineCursor == 0 && event.TargetUserID == 0 && len(event.MemberIDs) > 0:
		return gateway.EnqueueLocalMembers(ctx, req, event.MemberIDs, pending)
	default:
		logc.Alert(ctx, fmt.Sprintf("dropping push event %d: exactly one of target_user_id, member_ids without timeline_cursor, or member_ids with timeline_cursor must be set (target=%d members=%d timeline_cursor=%d)", event.MessageID, event.TargetUserID, len(event.MemberIDs), event.TimelineCursor))
		return nil
	}
}

// Consumers builds the RocketMQ consumer services of the gateway. The result is
// empty when the push topic is not configured.
func Consumers(ctx context.Context, svcCtx *svc.ServiceContext) []service.Service {
	conf := svcCtx.Config.PushConsumer
	conf.Group = pushConsumerGroupPrefix + svcCtx.Config.GatewayNodeID
	if svcCtx.Config.GatewayNodeID != "" {
		// Broker-side tag filter: only batches addressed to this node arrive.
		conf.Expression = svcCtx.Config.GatewayNodeID
	}

	return rocketmq.RegisterConsumer(ctx, nil, "push", conf, NewPushConsumer(svcCtx).Consume)
}

func timelineCursorPayload(event events.PushEvent, originTraceID string) *wspb.PushTimelineCursorPayload {
	return &wspb.PushTimelineCursorPayload{
		ConversationId: event.ConversationID,
		TimelineCursor: event.TimelineCursor,
		MessageId:      event.MessageID,
		SenderId:       event.SenderID,
		MessageType:    event.MessageType,
		SentAt:         event.SentAt,
		OriginTraceId:  originTraceID,
	}
}
