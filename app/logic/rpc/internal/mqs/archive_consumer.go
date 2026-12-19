package mqs

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/tracing"

	"github.com/zeromicro/go-zero/core/logc"
)

// archiveStore archives one message inside a transaction and reports the
// timeline seq it received together with the conversation type.
type archiveStore interface {
	ArchiveMessage(ctx context.Context, message orm.Message) (seq int64, conversationType string, err error)
}

// timelinePublisher publishes the event that lets core push a cursor for a
// newly archived group message.
type timelinePublisher interface {
	Publish(ctx context.Context, message rocketmq.Message) error
}

type ArchiveConsumer struct {
	ctx     context.Context
	store   archiveStore
	topic   string
	publish timelinePublisher
}

func NewArchiveConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *ArchiveConsumer {
	var store archiveStore
	if svcCtx.DAO != nil {
		store = svcCtx.DAO
	}

	var publish timelinePublisher
	if svcCtx.TimelineProducer != nil {
		publish = svcCtx.TimelineProducer
	}

	return &ArchiveConsumer{
		ctx:     ctx,
		store:   store,
		topic:   svcCtx.Config.TimelineProducerConf.Topic,
		publish: publish,
	}
}

// Consume implements the rocketmq handler interface.
//
// The archive transaction allocates the message's timeline seq. For a group
// conversation the consumer then publishes a TimelineEvent naming that seq, so
// core can push a cursor to large groups. A failed publish returns the error:
// the broker redelivers, ArchiveMessage recognizes the stored row and returns
// the seq it already has, and the event goes out without a duplicate row.
func (c *ArchiveConsumer) Consume(ctx context.Context, key string, value string) error {
	if c.store == nil {
		logc.Debugf(ctx, "no database configured, skipping archive (topic=archive)")
		return nil
	}

	var event events.TransferEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable archive event key=%s: %v payload=%q", key, err, value))
		return nil
	}

	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)

	ctx, span := tracing.StartMQConsumerSpan(ctx, "logic.rocketmq.archive.consume")
	defer span.End()

	contentJSON := json.RawMessage(event.Content)
	if !json.Valid(contentJSON) {
		encoded, err := json.Marshal(event.Content)
		if err != nil {
			encoded = []byte("{}")
		}
		contentJSON = encoded
	}

	// Marshal mentions to JSONB ([]byte)
	mentionsJSON, err := json.Marshal(event.Mentions)
	if err != nil {
		mentionsJSON = []byte("[]")
	}

	// Build clientMsgID pointer (nullable)
	var clientMsgID *string
	if event.ClientMsgID != "" {
		clientMsgID = &event.ClientMsgID
	}

	seq, conversationType, err := c.store.ArchiveMessage(ctx, orm.Message{
		ID:             event.MessageID,
		ConversationID: event.ConversationID,
		SenderID:       event.SenderID,
		MessageType:    event.MessageType,
		Content:        pgtypes.JSON(contentJSON),
		ClientMsgID:    clientMsgID,
		Mentions:       pgtypes.JSON(mentionsJSON),
	})
	if err != nil {
		span.RecordError(err)
		logc.Errorf(ctx, "failed to insert message %d: %v", event.MessageID, err)
		return err
	}

	logc.Infof(ctx, "archived message %d seq=%d", event.MessageID, seq)

	if sharedconversation.Type(conversationType) != sharedconversation.TypeGroup {
		return nil
	}

	if err := c.publishTimeline(ctx, event, seq); err != nil {
		span.RecordError(err)
		logc.Errorf(ctx, "failed to publish timeline event for message %d seq=%d: %v", event.MessageID, seq, err)
		return err
	}

	return nil
}

func (c *ArchiveConsumer) publishTimeline(ctx context.Context, event events.TransferEvent, seq int64) error {
	if c.publish == nil {
		logc.Alert(ctx, fmt.Sprintf("timeline event for message %d dropped: timeline producer is not configured", event.MessageID))
		return nil
	}

	body, err := json.Marshal(events.TimelineEvent{
		TraceContextFields: tracing.InjectTraceContext(ctx),
		ConversationID:     event.ConversationID,
		Seq:                seq,
		MessageID:          event.MessageID,
		SenderID:           event.SenderID,
		MessageType:        event.MessageType,
		SentAt:             event.Timestamp,
		DeviceID:           event.DeviceID,
	})
	if err != nil {
		return err
	}

	conversationKey := strconv.FormatInt(event.ConversationID, 10)
	return c.publish.Publish(ctx, rocketmq.Message{
		Topic: c.topic,
		Key:   conversationKey,
		Body:  body,
	})
}
