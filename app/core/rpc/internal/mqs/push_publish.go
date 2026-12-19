package mqs

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
)

type pushProducer interface {
	Publish(ctx context.Context, message rocketmq.Message) error
}

// publishBatch packs events addressed to one gateway node into a single message
// tagged with that node id. The FIFO sharding key stays the conversation id so
// per-conversation order is preserved.
func publishBatch(ctx context.Context, producer pushProducer, topic, conversationKey, nodeID string, batchEvents []events.PushEvent) error {
	if len(batchEvents) == 0 {
		return nil
	}

	body, err := json.Marshal(events.GatewayPushBatch{
		GatewayNodeID: nodeID,
		Events:        batchEvents,
	})
	if err != nil {
		return fmt.Errorf("marshal gateway push batch: %w", err)
	}

	if err := producer.Publish(ctx, rocketmq.Message{
		Topic:       topic,
		Tag:         nodeID,
		Key:         conversationKey,
		ShardingKey: conversationKey,
		Body:        body,
	}); err != nil {
		return err
	}

	return nil
}

// publishOffline sends one offline push event per recipient to the offline
// topic. It never touches the WebSocket gateway path.
func publishOffline(ctx context.Context, producer pushProducer, event events.OfflinePushEvent) error {
	body, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal offline push event: %w", err)
	}

	if err := producer.Publish(ctx, rocketmq.Message{
		Topic: events.TopicOfflinePush,
		Key:   strconv.FormatInt(event.TargetUserID, 10),
		Body:  body,
	}); err != nil {
		return err
	}

	return nil
}

// offlinePushEvent projects one push event onto a single offline recipient.
func offlinePushEvent(base events.PushEvent, targetUserID int64) events.OfflinePushEvent {
	return events.OfflinePushEvent{
		TraceContextFields: base.TraceContextFields,
		MessageID:          base.MessageID,
		IsSystem:           base.IsSystem,
		ConversationID:     base.ConversationID,
		ConversationType:   base.ConversationType,
		MessageType:        base.MessageType,
		Content:            base.Content,
		SenderID:           base.SenderID,
		SentAt:             base.SentAt,
		ClientMsgID:        base.ClientMsgID,
		Mentions:           base.Mentions,
		SenderInfo:         base.SenderInfo,
		SourceDeviceID:     base.SourceDeviceID,
		TargetUserID:       targetUserID,
		TimelineCursor:     base.TimelineCursor,
	}
}
