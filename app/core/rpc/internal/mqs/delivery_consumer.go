package mqs

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/push"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/tracing"

	"github.com/zeromicro/go-zero/core/logc"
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

	if c.push == nil {
		logc.Alert(ctx, fmt.Sprintf("dropping delivery event %d: push producer is not configured", event.MessageID))
		return nil
	}

	memberIDs, conversationType, err := c.resolveConversation(ctx, event)
	if err != nil {
		span.RecordError(err)

		if !event.IsSystem || len(event.TargetUserIDs) == 0 {
			// Nothing to fall back on: no recipient could be resolved, so the
			// error goes back to the broker for redelivery instead of acking a
			// notification nobody receives.
			return err
		}

		// A system message names its own recipients and only exists in groups,
		// so it survives a failed conversation lookup on those explicit targets.
		logc.Alert(ctx, fmt.Sprintf("conversation lookup failed for system message %d in conversation %d, pushing to %d explicit targets: %v",
			event.MessageID, event.ConversationID, len(event.TargetUserIDs), err))
		conversationType = string(sharedconversation.TypeGroup)
	}

	if event.IsSystem && len(event.TargetUserIDs) > 0 {
		memberIDs = event.TargetUserIDs
	}

	// A group at or above the threshold gets a cursor from TimelineConsumer
	// once the message is archived; the sender lookup below would be wasted.
	// System messages always keep full-body fan-out: their recipients include
	// members who already left and could not pull the timeline.
	if !event.IsSystem && !push.WriteFanout(conversationType, len(memberIDs), c.svcCtx.Config.GroupFanoutThreshold) {
		logc.Infof(ctx, "conversation %d has %d members (threshold %d): delivery consumer skips write fan-out, the timeline consumer pushes a cursor",
			event.ConversationID, len(memberIDs), c.svcCtx.Config.GroupFanoutThreshold)
		return nil
	}
	senderInfo, err := push.SenderInfoForUser(ctx, c.svcCtx, event.SenderID)
	if err != nil {
		span.RecordError(err)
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
	}

	onlineByNode, offline, err := push.PartitionMembers(ctx, c.svcCtx, memberIDs)
	if err != nil {
		span.RecordError(err)
		return err
	}

	conversationKey := strconv.FormatInt(event.ConversationID, 10)
	for _, nodeID := range push.SortedNodeIDs(onlineByNode) {
		nodeMembers := onlineByNode[nodeID]
		batchEvents := batchEventsForNode(base, conversationType, nodeMembers)

		if err := publishBatch(ctx, c.push, c.topic, conversationKey, nodeID, batchEvents); err != nil {
			span.RecordError(err)
			return err
		}
	}

	for _, targetUserID := range offline {
		if targetUserID == event.SenderID {
			continue
		}

		if err := publishOffline(ctx, c.push, offlinePushEvent(base, targetUserID)); err != nil {
			span.RecordError(err)
			return err
		}
	}

	return nil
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
