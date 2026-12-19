package mqs

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/push"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/tracing"

	"github.com/zeromicro/go-zero/core/logc"
)

// TimelineConsumer turns archived group messages into cursor pushes.
//
// logic publishes a TimelineEvent after the archive transaction commits, so the
// seq it names is already readable through the timeline endpoint. Groups below
// GroupFanoutThreshold already received the full body from DeliveryConsumer and
// are skipped here. Groups at or above it get one PushEvent whose
// TimelineCursor names the archived seq and whose Content is empty: recipients
// pull the body themselves.
type TimelineConsumer struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	push   pushProducer
	topic  string
}

func NewTimelineConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *TimelineConsumer {
	consumer := &TimelineConsumer{
		ctx:    ctx,
		svcCtx: svcCtx,
		topic:  svcCtx.Config.PushProducerConf.Topic,
	}
	// Leave the interface field unset when RocketMQ is disabled: Consume then logs
	// the drop instead of publishing into a nil producer.
	if svcCtx.PushProducer != nil {
		consumer.push = svcCtx.PushProducer
	}

	return consumer
}

// Consume publishes a cursor-only PushEvent for a large group.
func (c *TimelineConsumer) Consume(ctx context.Context, key string, value string) error {
	logc.Infof(ctx, "consuming timeline event, key=%s", key)

	var event events.TimelineEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable timeline event key=%s: %v payload=%q", key, err, value))
		return nil
	}

	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)

	ctx, span := tracing.StartMQConsumerSpan(ctx, "core.rocketmq.timeline.consume")
	defer span.End()

	logc.Infof(ctx, "timeline event: msg_id=%d conv=%d seq=%d sender=%d",
		event.MessageID, event.ConversationID, event.Seq, event.SenderID)

	if c.push == nil {
		logc.Alert(ctx, fmt.Sprintf("dropping timeline event %d: push producer is not configured", event.MessageID))
		return nil
	}

	memberIDs, conversationType, err := push.ConversationRecipients(ctx, c.svcCtx, event.ConversationID)
	if err != nil {
		span.RecordError(err)
		return err
	}

	if push.WriteFanout(conversationType, len(memberIDs), c.svcCtx.Config.GroupFanoutThreshold) {
		logc.Infof(ctx, "conversation %d has %d members (threshold %d): delivery consumer already wrote fan-out, skipping cursor push",
			event.ConversationID, len(memberIDs), c.svcCtx.Config.GroupFanoutThreshold)
		return nil
	}

	outbound := events.PushEvent{
		TraceContextFields: tracing.InjectTraceContext(ctx),
		MessageID:          event.MessageID,
		ConversationID:     event.ConversationID,
		ConversationType:   conversationType,
		MessageType:        event.MessageType,
		Content:            "",
		SenderID:           event.SenderID,
		SentAt:             event.SentAt,
		SourceDeviceID:     event.DeviceID,
		MemberIDs:          memberIDs,
		TimelineCursor:     event.Seq,
	}

	body, err := json.Marshal(outbound)
	if err != nil {
		span.RecordError(err)
		return err
	}

	conversationKey := strconv.FormatInt(event.ConversationID, 10)
	if err := c.push.Publish(ctx, rocketmq.Message{
		Topic:       c.topic,
		Key:         conversationKey,
		ShardingKey: conversationKey,
		Body:        body,
	}); err != nil {
		span.RecordError(err)
		return err
	}

	return nil
}
