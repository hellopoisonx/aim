// Package mqs subscribes the gateway to the topics it delivers to clients.
package mqs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	gwpb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"
	wspb "github.com/hellopoisonx/aim/shared/proto/ws/pb"

	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/service"
)

// Every node subscribes with a distinct group, so the topic broadcasts to all of them
// and each node delivers only to its local connections.
const pushConsumerGroupPrefix = "aim-gateway-push-"

// PushConsumer turns push events into local WebSocket writes.
type PushConsumer struct {
	svcCtx *svc.ServiceContext
}

func NewPushConsumer(svcCtx *svc.ServiceContext) *PushConsumer {
	return &PushConsumer{svcCtx: svcCtx}
}

func (c *PushConsumer) Consume(ctx context.Context, key string, value string) error {
	var event events.PushEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		// A malformed payload never decodes on redelivery: dropping it keeps the
		// queue moving instead of replaying the same poison message forever.
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable push event key=%s: %v payload=%q", key, err, value))
		return nil
	}

	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)

	ctx, span := tracing.StartMQConsumerSpan(ctx, "gateway.rocketmq.push.consume")
	defer span.End()

	gateway := c.svcCtx.Gateway()
	if gateway == nil {
		logc.Alert(ctx, fmt.Sprintf("dropping push event %d for conversation %d: gateway is not configured", event.MessageID, event.ConversationID))
		return nil
	}

	req := &gwpb.PushMessageReq{
		MessageId:        event.MessageID,
		ConversationId:   event.ConversationID,
		ConversationType: event.ConversationType,
		MessageType:      event.MessageType,
		Content:          event.Content,
		SenderId:         event.SenderID,
		SentAt:           event.SentAt,
		ClientMsgId:      event.ClientMsgID,
		Mentions:         event.Mentions,
		SourceDeviceId:   event.SourceDeviceID,
	}
	if event.SenderInfo != nil {
		req.SenderInfo = &gwpb.SenderInfo{
			Name:  event.SenderInfo.Name,
			Email: event.SenderInfo.Email,
		}
	}

	var err error

	switch {
	case event.TimelineCursor != 0 && event.TargetUserID == 0 && len(event.MemberIDs) > 0:
		// Large group: core sent the cursor only, the body stays on the timeline.
		err = gateway.DeliverLocalCursor(ctx, timelineCursorPayload(event), event.MemberIDs, event.SenderID, event.SourceDeviceID)
	case event.TimelineCursor == 0 && event.TargetUserID != 0 && len(event.MemberIDs) == 0:
		// Direct conversation: core already wrote one copy per recipient.
		req.TargetUserId = event.TargetUserID
		err = gateway.DeliverLocal(ctx, req)
	case event.TimelineCursor == 0 && event.TargetUserID == 0 && len(event.MemberIDs) > 0:
		err = gateway.DeliverLocalMembers(ctx, req, event.MemberIDs)
	default:
		logc.Alert(ctx, fmt.Sprintf("dropping push event %d: exactly one of target_user_id, member_ids without timeline_cursor, or member_ids with timeline_cursor must be set (target=%d members=%d timeline_cursor=%d)", event.MessageID, event.TargetUserID, len(event.MemberIDs), event.TimelineCursor))
		return nil
	}

	if err != nil {
		span.RecordError(err)
		return err
	}

	return nil
}

// Consumers builds the RocketMQ consumer services of the gateway. The result is
// empty when the push topic is not configured.
func Consumers(ctx context.Context, svcCtx *svc.ServiceContext) []service.Service {
	conf := svcCtx.Config.PushConsumer
	conf.Group = pushConsumerGroupPrefix + svcCtx.Config.GatewayNodeID

	return rocketmq.RegisterConsumer(ctx, nil, "push", conf, NewPushConsumer(svcCtx).Consume)
}

func timelineCursorPayload(event events.PushEvent) *wspb.PushTimelineCursorPayload {
	return &wspb.PushTimelineCursorPayload{
		ConversationId: event.ConversationID,
		TimelineCursor: event.TimelineCursor,
		MessageId:      event.MessageID,
		SenderId:       event.SenderID,
		MessageType:    event.MessageType,
		SentAt:         event.SentAt,
	}
}
