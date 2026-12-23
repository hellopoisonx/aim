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

// TimelineConsumer turns archived group messages into cursor pushes.
//
// logic publishes a TimelineEvent after the archive transaction commits, so the
// seq it names is already readable through the timeline endpoint. Groups that
// core decided to write fan out (few active focus devices, or the member-count
// fallback) already received the full body from DeliveryConsumer and are
// skipped here. Groups chosen for cursor pushes get one packed batch per
// gateway node whose PushEvents carry the online members on that node and
// TimelineCursor as the archived seq; recipients pull the body themselves.
// Offline members get OfflinePushEvent messages.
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
	if svcCtx.PushProducer != nil {
		consumer.push = svcCtx.PushProducer
	}

	return consumer
}

// Consume publishes cursor-only pushes for a large group, one packed batch per
// gateway node and one offline event per offline member.
func (c *TimelineConsumer) Consume(ctx context.Context, key string, value string) error {
	logc.Infof(ctx, "consuming timeline event, key=%s", key)

	var event events.TimelineEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable timeline event key=%s: %v payload=%q", key, err, value))
		return nil
	}

	// System messages are always pushed as full bodies to their explicit targets
	// by DeliveryConsumer, so a cursor push would duplicate them and could never
	// reach recipients who already left the group.
	if event.MessageType == sharedconversation.MessageTypeSystem {
		logc.Infof(ctx, "timeline event %d is a system message: delivery consumer owns its push", event.MessageID)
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

	// Timeline events only exist for group conversations. Check the focus
	// directory before resolving members: when the focus count stays below the
	// threshold the message is write-fanned-out and this consumer has nothing
	// to do, so the member RPC would be wasted.
	if c.svcCtx.FocusDirectory != nil {
		decision := push.DecideFanout(ctx, c.svcCtx, event.MessageID, event.ConversationID, string(sharedconversation.TypeGroup), 0)
		if decision.FocusKnown && decision.WriteFanout {
			logc.Infof(ctx, "conversation %d has %d active focus devices (threshold %d): delivery consumer already wrote fan-out, skipping cursor push",
				event.ConversationID, decision.ActiveFocus, decision.Threshold)
			return nil
		}
	}

	memberIDs, conversationType, err := push.ConversationRecipients(ctx, c.svcCtx, event.ConversationID)
	if err != nil {
		span.RecordError(err)
		return err
	}

	decision := push.DecideFanout(ctx, c.svcCtx, event.MessageID, event.ConversationID, conversationType, len(memberIDs))
	if decision.WriteFanout {
		if decision.FocusKnown {
			logc.Infof(ctx, "conversation %d has %d active focus devices (threshold %d): delivery consumer already wrote fan-out, skipping cursor push",
				event.ConversationID, decision.ActiveFocus, decision.Threshold)
		} else {
			logc.Infof(ctx, "conversation %d has %d members (threshold %d): delivery consumer already wrote fan-out, skipping cursor push",
				event.ConversationID, len(memberIDs), decision.Threshold)
		}
		return nil
	}

	onlineByNode, offline, err := push.PartitionMembers(ctx, c.svcCtx, memberIDs)
	if err != nil {
		span.RecordError(err)
		return err
	}

	base := events.PushEvent{
		TraceContextFields: tracing.InjectTraceContext(ctx),
		MessageID:          event.MessageID,
		ConversationID:     event.ConversationID,
		ConversationType:   conversationType,
		MessageType:        event.MessageType,
		Content:            "",
		SenderID:           event.SenderID,
		SentAt:             event.SentAt,
		SourceDeviceID:     event.DeviceID,
		OriginTraceID:      tracing.TraceIDFromContext(ctx),
		TimelineCursor:     event.Seq,
	}

	conversationKey := strconv.FormatInt(event.ConversationID, 10)
	for _, nodeID := range push.SortedNodeIDs(onlineByNode) {
		shared := base
		shared.MemberIDs = onlineByNode[nodeID]

		if err := publishBatch(ctx, c.push, c.topic, conversationKey, nodeID, []events.PushEvent{shared}); err != nil {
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
