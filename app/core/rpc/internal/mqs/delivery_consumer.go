package mqs

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/push"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/tracing"

	"github.com/zeromicro/go-zero/core/logc"
	"go.opentelemetry.io/otel/trace"
)

type DeliveryConsumer struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	push   pushProducer
	topic  string
}

func NewDeliveryConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *DeliveryConsumer {
	consumer := &DeliveryConsumer{
		ctx:    ctx,
		svcCtx: svcCtx,
		topic:  svcCtx.Config.PushProducerConf.Topic,
	}
	if svcCtx.PushProducer != nil {
		consumer.push = svcCtx.PushProducer
	}

	return consumer
}

// TODO(perf): DeliveryConsumer 吞吐是 200 人群写扩散的当前服务端瓶颈。
// 第七轮压测（2026-12-22，Tempo，320 条广播 / 63,680 帧）实测：本消费者
// Concurrency=1，FIFO 单队列串行消费约 247 msg/s（每条约 4.05ms = Consume
// span p50 2.65ms + dispatch/ack 约 1.4ms），320 条需 ~1.3s；同期 gateway
// push.consume 已并行写帧（p50 1.47ms/条，49.6k 帧/s），不再是瓶颈。
// 优化方向（都必须保持同一 conversation 内的 FIFO 顺序）：
//  1. 去掉每条消息重复的 RPC：deliver 里 GetConversationMembers 调 2 次、
//     GetUserInfo 调 2 次，合并/复用一次结果；
//  2. 会话成员列表、发送者信息的短 TTL 本地/Redis 缓存（成员变动走失效）；
//  3. 把 BatchEvents 构造、SenderInfo、PartitionMembers 等可并行的部分从
//     串行链路里移出，或按 conversation_id 分片做保序并发（不要直接调大
//     本 FIFO consumer 的 Concurrency，单队列乱序）。
func (c *DeliveryConsumer) Consume(ctx context.Context, key string, value string) error {
	logc.Infof(ctx, "consuming delivery event, key=%s", key)

	var event events.TransferEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable delivery event key=%s: %v payload=%q", key, err, value))
		return nil
	}

	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)

	ctx, span := tracing.StartMQConsumerSpan(ctx, "core.rocketmq.delivery.consume")
	defer span.End()

	logc.Infof(ctx, "delivery event: msg_id=%d sender=%d conv=%d type=%s",
		event.MessageID, event.SenderID, event.ConversationID, event.MessageType)

	err := c.deliver(ctx, span, event)
	if err == nil {
		return nil
	}
	span.RecordError(err)

	if !event.IsSystem {
		return err
	}

	// A system notification must never hold up its FIFO group: left
	// unacknowledged, it would block every later message of the same
	// conversation until logic recovers. It is acknowledged here and moved to
	// the dead-letter topic, where the untouched payload can be inspected and
	// replayed.
	logc.Alert(ctx, fmt.Sprintf("system message %d in conversation %d failed to deliver, moving it to %s: %v",
		event.MessageID, event.ConversationID, events.TopicDeadLetter, err))
	c.deadLetter(ctx, key, value, err)
	return nil
}

// deliver resolves the recipients and publishes the push events. Every failure
// goes back to Consume, which decides between broker redelivery and the
// dead-letter topic.
func (c *DeliveryConsumer) deliver(ctx context.Context, span trace.Span, event events.TransferEvent) error {
	if c.push == nil {
		logc.Alert(ctx, fmt.Sprintf("dropping delivery event %d: push producer is not configured", event.MessageID))
		return nil
	}

	memberIDs, conversationType, err := c.resolveConversation(ctx, event)
	if err != nil {
		if !event.IsSystem || len(event.TargetUserIDs) == 0 {
			return err
		}

		// A system message names its own recipients and only exists in groups,
		// so it survives a failed conversation lookup on those explicit targets.
		span.RecordError(err)
		logc.Alert(ctx, fmt.Sprintf("conversation lookup failed for system message %d in conversation %d, pushing to %d explicit targets: %v",
			event.MessageID, event.ConversationID, len(event.TargetUserIDs), err))
		conversationType = string(sharedconversation.TypeGroup)
	}

	if event.IsSystem && len(event.TargetUserIDs) > 0 {
		memberIDs = event.TargetUserIDs
	}

	// A group whose active focus devices reach the threshold gets a cursor from
	// TimelineConsumer once the message is archived; the sender lookup below
	// would be wasted. System messages always keep full-body fan-out: their
	// recipients include members who already left and could not pull the
	// timeline.
	if !event.IsSystem {
		decision := push.DecideFanout(ctx, c.svcCtx, event.MessageID, event.ConversationID, conversationType, len(memberIDs))
		if !decision.WriteFanout {
			if decision.FocusKnown {
				logc.Infof(ctx, "conversation %d has %d active focus devices (threshold %d): delivery consumer skips write fan-out, the timeline consumer pushes a cursor",
					event.ConversationID, decision.ActiveFocus, decision.Threshold)
			} else {
				logc.Infof(ctx, "conversation %d has %d members (threshold %d): delivery consumer skips write fan-out, the timeline consumer pushes a cursor",
					event.ConversationID, len(memberIDs), decision.Threshold)
			}
			return nil
		}
	}

	senderInfo, err := push.SenderInfoForUser(ctx, c.svcCtx, event.SenderID)
	if err != nil {
		return err
	}

	base := events.PushEvent{
		TraceContextFields: tracing.InjectTraceContext(ctx),
		MessageID:          event.MessageID,
		IsSystem:           event.IsSystem,
		ConversationID:     event.ConversationID,
		ConversationType:   conversationType,
		MessageType:        event.MessageType,
		Content:            event.Content,
		SenderID:           event.SenderID,
		SentAt:             event.Timestamp,
		ClientMsgID:        event.ClientMsgID,
		Mentions:           event.Mentions,
		SenderInfo: &events.SenderInfo{
			Name:  senderInfo.GetName(),
			Email: senderInfo.GetEmail(),
		},
		SourceDeviceID: event.DeviceID,
		OriginTraceID:  tracing.TraceIDFromContext(ctx),
	}

	onlineByNode, offline, err := push.PartitionMembers(ctx, c.svcCtx, memberIDs)
	if err != nil {
		return err
	}

	conversationKey := strconv.FormatInt(event.ConversationID, 10)
	for _, nodeID := range push.SortedNodeIDs(onlineByNode) {
		nodeMembers := onlineByNode[nodeID]
		batchEvents := batchEventsForNode(base, conversationType, nodeMembers)

		if err := publishBatch(ctx, c.push, c.topic, conversationKey, nodeID, batchEvents); err != nil {
			return err
		}
	}

	for _, targetUserID := range offline {
		if targetUserID == event.SenderID {
			continue
		}

		if err := publishOffline(ctx, c.push, offlinePushEvent(base, targetUserID)); err != nil {
			return err
		}
	}

	return nil
}

// deadLetter moves a failed system message to the dead-letter topic with its
// untouched payload so the event can be replayed. Publishing is best-effort:
// the source message is acknowledged either way, because leaving it
// unacknowledged is exactly the blocking this path exists to avoid.
func (c *DeliveryConsumer) deadLetter(ctx context.Context, key, value string, cause error) {
	envelope := events.DeadLetterEnvelope{
		TraceContextFields: tracing.InjectTraceContext(ctx),
		SourceTopic:        events.TopicConversationEvents,
		Group:              c.svcCtx.Config.ConversationEventConsumerConf.Group,
		Key:                key,
		Body:               value,
		Error:              cause.Error(),
		FailedAt:           time.Now().UnixMilli(),
	}

	if err := publishDeadLetter(ctx, c.push, envelope); err != nil {
		logc.Errorf(ctx, "dead-letter publish failed for system message key=%s, event lost: %v (cause: %v)", key, err, cause)
	}
}

func batchEventsForNode(base events.PushEvent, conversationType string, nodeMembers []int64) []events.PushEvent {
	if len(nodeMembers) == 0 {
		return nil
	}

	if conversationType != string(sharedconversation.TypeDirect) {
		shared := base
		shared.MemberIDs = nodeMembers
		return []events.PushEvent{shared}
	}

	outbound := make([]events.PushEvent, 0, len(nodeMembers))
	for _, targetUserID := range nodeMembers {
		eventCopy := base
		eventCopy.TargetUserID = targetUserID
		outbound = append(outbound, eventCopy)
	}

	return outbound
}

func (c *DeliveryConsumer) resolveConversation(ctx context.Context, event events.TransferEvent) ([]int64, string, error) {
	memberIDs, conversationType, err := push.ConversationRecipients(ctx, c.svcCtx, event.ConversationID)
	if err != nil {
		return nil, "", err
	}

	if len(memberIDs) == 0 {
		return []int64{event.SenderID}, conversationType, nil
	}

	return memberIDs, conversationType, nil
}
