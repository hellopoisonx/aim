package mqs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/cache"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	tracesdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type fakePushProducer struct {
	messages  []rocketmq.Message
	err       error
	failTopic string // when set, only publishes to this topic fail with err
}

func (f *fakePushProducer) Publish(_ context.Context, message rocketmq.Message) error {
	if f.err != nil && (f.failTopic == "" || f.failTopic == message.Topic) {
		return f.err
	}
	f.messages = append(f.messages, message)
	return nil
}

func decodeBatch(t *testing.T, producer *fakePushProducer, i int) events.GatewayPushBatch {
	t.Helper()

	require.Greater(t, len(producer.messages), i)

	var batch events.GatewayPushBatch
	require.NoError(t, json.Unmarshal(producer.messages[i].Body, &batch))

	return batch
}

func decodeOffline(t *testing.T, producer *fakePushProducer, i int) events.OfflinePushEvent {
	t.Helper()

	require.Greater(t, len(producer.messages), i)

	var offline events.OfflinePushEvent
	require.NoError(t, json.Unmarshal(producer.messages[i].Body, &offline))

	return offline
}

func newDeliveryConsumer(producer *fakePushProducer, conversation *fakeConversationClient) *DeliveryConsumer {
	svcCtx := &svc.ServiceContext{}
	if conversation != nil {
		svcCtx.LogicConversationClient = conversation
	}

	consumer := NewDeliveryConsumer(context.Background(), svcCtx)
	consumer.push = producer
	consumer.topic = events.TopicGatewayPush

	return consumer
}

func transferEventValue(t *testing.T, event events.TransferEvent) string {
	t.Helper()

	value, err := json.Marshal(event)
	require.NoError(t, err)

	return string(value)
}

func TestDeliveryConsumer_DirectConversationPacksRecipientsIntoOneBatch(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 200},
		conversationType: "direct",
	})

	event := events.TransferEvent{
		MessageID:      12345,
		SenderID:       100,
		DeviceID:       "sender-device",
		ConversationID: 200,
		MessageType:    "text",
		Content:        "hello world",
		ClientMsgID:    "client-msg-1",
		Mentions:       []string{"200"},
		Timestamp:      1700000000000,
	}

	require.NoError(t, consumer.Consume(context.Background(), "200", transferEventValue(t, event)))

	require.Len(t, producer.messages, 1, "both default-node recipients are packed into one message")
	message := producer.messages[0]
	require.Equal(t, events.TopicGatewayPush, message.Topic)
	require.Equal(t, "200", message.Key)
	require.Equal(t, "200", message.ShardingKey, "the conversation id keeps the topic ordered")

	batch := decodeBatch(t, producer, 0)
	require.Empty(t, batch.GatewayNodeID)
	require.Empty(t, message.Tag)
	require.Len(t, batch.Events, 2, "a direct conversation writes one copy per recipient")

	first := batch.Events[0]
	second := batch.Events[1]
	require.Equal(t, int64(100), first.TargetUserID)
	require.Equal(t, int64(200), second.TargetUserID)
	require.Empty(t, first.MemberIDs, "a write-fan-out copy carries no member snapshot")
	require.Empty(t, second.MemberIDs)

	for _, push := range batch.Events {
		require.Equal(t, int64(12345), push.MessageID)
		require.Equal(t, int64(200), push.ConversationID)
		require.Equal(t, "direct", push.ConversationType)
		require.Equal(t, "text", push.MessageType)
		require.Equal(t, "hello world", push.Content)
		require.Equal(t, int64(100), push.SenderID)
		require.Equal(t, "client-msg-1", push.ClientMsgID)
		require.Equal(t, []string{"200"}, push.Mentions)
		require.Equal(t, int64(1700000000000), push.SentAt)
		require.Equal(t, "sender-device", push.SourceDeviceID)
		require.NotNil(t, push.SenderInfo)
	}
}

func TestDeliveryConsumer_GroupConversationPublishesOneSharedEvent(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	})

	event := events.TransferEvent{
		MessageID:      555,
		SenderID:       100,
		DeviceID:       "sender-device",
		ConversationID: 900,
		MessageType:    "text",
		Content:        "hi group",
		ClientMsgID:    "client-group-1",
		Timestamp:      1700000000000,
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))

	require.Len(t, producer.messages, 1, "a group conversation publishes one packed batch")

	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 1)
	push := batch.Events[0]
	require.Zero(t, push.TargetUserID, "a read-fan-out event has no single recipient")
	require.Equal(t, []int64{100, 200, 300}, push.MemberIDs)
	require.Equal(t, "group", push.ConversationType)
	require.Equal(t, "900", producer.messages[0].ShardingKey)
	require.Empty(t, producer.messages[0].Tag)
}

func TestDeliveryConsumer_PacksSameNodeAndSplitsOtherNodes(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	})
	consumer.svcCtx.PresenceStore = fakePresenceStore{
		online: map[int64]bool{100: true, 200: true, 300: false},
		nodes: map[int64][]string{
			100: {"node-a"},
			200: {"node-a"},
			300: {"node-b"},
		},
	}

	event := events.TransferEvent{MessageID: 558, SenderID: 100, ConversationID: 902, MessageType: "text", Content: "split", ClientMsgID: "c-split"}

	require.NoError(t, consumer.Consume(context.Background(), "902", transferEventValue(t, event)))

	require.Len(t, producer.messages, 2, "one push batch for the online node and one offline event")
	require.Equal(t, events.TopicGatewayPush, producer.messages[0].Topic)
	require.Equal(t, "node-a", producer.messages[0].Tag)
	require.Equal(t, events.TopicOfflinePush, producer.messages[1].Topic)
	require.Empty(t, producer.messages[1].Tag)

	batch := decodeBatch(t, producer, 0)
	require.Equal(t, "node-a", batch.GatewayNodeID)
	require.Len(t, batch.Events, 1)
	require.Equal(t, []int64{100, 200}, batch.Events[0].MemberIDs)

	offline := decodeOffline(t, producer, 1)
	require.Equal(t, int64(300), offline.TargetUserID)
	require.Equal(t, int64(558), offline.MessageID)
	require.Equal(t, "split", offline.Content)
	require.Equal(t, "300", producer.messages[1].Key, "offline events are keyed by target user")
}

func TestDeliveryConsumer_RoutesEachNodeAndSkipsOfflineSender(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "direct",
	})
	consumer.svcCtx.PresenceStore = fakePresenceStore{
		online: map[int64]bool{100: false, 200: true},
		nodes: map[int64][]string{
			100: {"node-a"},
			200: {"node-b"},
		},
	}

	event := events.TransferEvent{MessageID: 559, SenderID: 100, ConversationID: 903, MessageType: "text", Content: "direct split", ClientMsgID: "c-direct-split"}

	require.NoError(t, consumer.Consume(context.Background(), "903", transferEventValue(t, event)))
	require.Len(t, producer.messages, 1, "the offline sender gets no offline push for its own message")

	require.Equal(t, events.TopicGatewayPush, producer.messages[0].Topic)
	require.Equal(t, "node-b", producer.messages[0].Tag)
	batch := decodeBatch(t, producer, 0)
	require.Equal(t, "node-b", batch.GatewayNodeID)
	require.Len(t, batch.Events, 1)
	require.Equal(t, int64(200), batch.Events[0].TargetUserID)
}

func TestDeliveryConsumer_PresenceLookupFailureReturnsError(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "direct",
	})
	consumer.svcCtx.PresenceStore = fakePresenceStore{err: errors.New("redis down")}

	event := events.TransferEvent{MessageID: 560, SenderID: 100, ConversationID: 904, MessageType: "text", Content: "hello", ClientMsgID: "c-presence"}

	err := consumer.Consume(context.Background(), "904", transferEventValue(t, event))
	require.Error(t, err)
	require.Empty(t, producer.messages)
}

func TestDeliveryConsumer_DropsUndecodablePayload(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, nil)

	require.NoError(t, consumer.Consume(context.Background(), "200", "invalid json{"))
	require.Empty(t, producer.messages)
}

func TestDeliveryConsumer_PublishFailureIsReturned(t *testing.T) {
	producer := &fakePushProducer{err: errors.New("broker unavailable")}
	consumer := newDeliveryConsumer(producer, nil)

	event := events.TransferEvent{MessageID: 1, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello", ClientMsgID: "c1"}
	err := consumer.Consume(context.Background(), "200", transferEventValue(t, event))
	require.Error(t, err)
}

func TestDeliveryConsumer_MemberLookupFailurePublishesNothing(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{err: errors.New("logic unavailable")})

	event := events.TransferEvent{MessageID: 1, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello", ClientMsgID: "c1"}
	err := consumer.Consume(context.Background(), "200", transferEventValue(t, event))
	require.Error(t, err)
	require.Empty(t, producer.messages)
}

func TestDeliveryConsumer_WithoutProducerDropsEvent(t *testing.T) {
	consumer := NewDeliveryConsumer(context.Background(), &svc.ServiceContext{})

	event := events.TransferEvent{MessageID: 1, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello", ClientMsgID: "c1"}
	require.NoError(t, consumer.Consume(context.Background(), "200", transferEventValue(t, event)))
}

func TestDeliveryConsumer_PropagatesTraceContext(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, nil)

	event := events.TransferEvent{
		TraceContextFields: tracing.TraceContextFields{TraceParent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		MessageID:          12345,
		SenderID:           100,
		ConversationID:     200,
		MessageType:        "text",
		Content:            "hello world",
		ClientMsgID:        "client-msg-1",
		Timestamp:          1700000000000,
	}

	require.NoError(t, consumer.Consume(context.Background(), "200", transferEventValue(t, event)))
	require.Len(t, producer.messages, 1)

	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 1)
	require.Contains(t, batch.Events[0].TraceParent, "4bf92f3577b34da6a3ce929d0e0e4736")
	require.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", batch.Events[0].OriginTraceID)
}

func TestDeliveryConsumer_PublishFailureRecordsSpanError(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tp := tracesdk.NewTracerProvider(tracesdk.WithSpanProcessor(spans))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	producer := &fakePushProducer{err: errors.New("broker unavailable")}
	consumer := newDeliveryConsumer(producer, nil)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello", ClientMsgID: "client-1", Timestamp: 1700000000000}
	require.Error(t, consumer.Consume(context.Background(), "200", transferEventValue(t, event)))

	ended := spans.Ended()
	require.NotEmpty(t, ended)
	require.NotEmpty(t, ended[0].Events())
}

func TestConsumers_ReturnsQueueService(t *testing.T) {
	svcCtx := &svc.ServiceContext{
		Config: config.Config{
			DeliveryConsumerConf: rocketmq.ConsumerConf{EndpointConf: rocketmq.EndpointConf{Endpoint: "127.0.0.1:8081"}, Group: "test-group", Topic: "test-topic", Concurrency: 1},
		},
	}

	services := Consumers(context.Background(), svcCtx)
	require.Len(t, services, 1)
}

func newDeliveryConsumerWithThreshold(producer *fakePushProducer, conversation *fakeConversationClient, threshold int) *DeliveryConsumer {
	consumer := newDeliveryConsumer(producer, conversation)
	consumer.svcCtx.Config.GroupFanoutThreshold = threshold
	return consumer
}

func TestDeliveryConsumer_GroupAtThresholdSkipsWriteFanout(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumerWithThreshold(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}, 3)

	event := events.TransferEvent{
		MessageID:      555,
		SenderID:       100,
		DeviceID:       "sender-device",
		ConversationID: 900,
		MessageType:    "text",
		Content:        "hi big group",
		ClientMsgID:    "client-big-1",
		Timestamp:      1700000000000,
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))
	require.Empty(t, producer.messages, "a group at the threshold is pushed by TimelineConsumer after archiving")
}

func TestDeliveryConsumer_GroupBelowThresholdStillWritesFanout(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumerWithThreshold(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "group",
	}, 3)

	event := events.TransferEvent{MessageID: 556, SenderID: 100, ConversationID: 900, MessageType: "text", Content: "hi small group", ClientMsgID: "client-small-1"}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))
	require.Len(t, producer.messages, 1)
	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 1)
	push := batch.Events[0]
	require.Equal(t, "hi small group", push.Content)
	require.Zero(t, push.TimelineCursor)
}

func TestDeliveryConsumer_DirectConversationIgnoresGroupThreshold(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumerWithThreshold(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "direct",
	}, 1)

	event := events.TransferEvent{MessageID: 557, SenderID: 100, ConversationID: 901, MessageType: "text", Content: "hi direct", ClientMsgID: "client-direct-1"}

	require.NoError(t, consumer.Consume(context.Background(), "901", transferEventValue(t, event)))
	require.Len(t, producer.messages, 1, "both direct recipients on the default node share one batch")
	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 2)
}

func TestDeliveryConsumer_SystemMessagePushesExplicitTargetsAsFullBody(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumerWithThreshold(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}, 3)

	event := events.TransferEvent{
		MessageID:      600,
		ConversationID: 900,
		SenderID:       0,
		MessageType:    "system",
		Content:        `{"event":"member_removed"}`,
		Timestamp:      1700000000000,
		IsSystem:       true,
		// The removed member is no longer a conversation member but must still
		// receive the notification.
		TargetUserIDs: []int64{100, 200, 400},
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))
	require.Len(t, producer.messages, 1, "system messages keep full-body fan-out at every group size")

	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 1)
	push := batch.Events[0]
	require.True(t, push.IsSystem)
	require.Equal(t, "system", push.MessageType)
	require.Zero(t, push.SenderID)
	require.Equal(t, `{"event":"member_removed"}`, push.Content)
	require.Equal(t, []int64{100, 200, 400}, push.MemberIDs, "recipients come from target_user_ids, not the member list")
	require.Zero(t, push.TimelineCursor)
	require.NotNil(t, push.SenderInfo)
}

func TestDeliveryConsumer_SystemMessageSurvivesConversationLookupFailure(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tp := tracesdk.NewTracerProvider(tracesdk.WithSpanProcessor(spans))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{err: errors.New("logic unavailable")})

	event := events.TransferEvent{
		MessageID:      601,
		ConversationID: 900,
		MessageType:    "system",
		Content:        `{"event":"group_dismissed"}`,
		IsSystem:       true,
		TargetUserIDs:  []int64{100, 200},
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))
	require.Len(t, producer.messages, 1)
	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 1)
	require.Equal(t, []int64{100, 200}, batch.Events[0].MemberIDs)
	require.Equal(t, "group", batch.Events[0].ConversationType)

	ended := spans.Ended()
	require.NotEmpty(t, ended)
	require.NotEmpty(t, ended[0].Events(), "the degraded path keeps the lookup failure on the span")
}

func TestDeliveryConsumer_SystemMessageWithoutTargetsGoesToDeadLetter(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tp := tracesdk.NewTracerProvider(tracesdk.WithSpanProcessor(spans))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{err: errors.New("logic unavailable")})

	// Without target_user_ids the lookup is the only source of recipients. The
	// message is still acknowledged: a system notification must never block the
	// conversation's FIFO group, so the failure goes to the dead-letter topic
	// with the untouched payload for replay.
	event := events.TransferEvent{
		MessageID:      602,
		ConversationID: 900,
		MessageType:    "system",
		Content:        `{"event":"group_dismissed"}`,
		IsSystem:       true,
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))
	require.Empty(t, pushes(producer), "no gateway push is published")

	letters := deadLetters(t, producer)
	require.Len(t, letters, 1)
	require.Equal(t, events.TopicConversationEvents, letters[0].SourceTopic)
	require.Equal(t, "900", letters[0].Key)
	require.Equal(t, transferEventValue(t, event), letters[0].Body, "the untouched payload is kept for replay")
	require.Contains(t, letters[0].Error, "logic unavailable")
	require.Positive(t, letters[0].FailedAt)

	ended := spans.Ended()
	require.NotEmpty(t, ended)
	require.NotEmpty(t, ended[0].Events(), "the dead-letter path records the failure on the span")
}

func TestDeliveryConsumer_SystemMessagePublishFailureGoesToDeadLetter(t *testing.T) {
	producer := &fakePushProducer{err: errors.New("broker unavailable"), failTopic: events.TopicGatewayPush}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "group",
	})

	event := events.TransferEvent{
		MessageID:      604,
		ConversationID: 900,
		MessageType:    "system",
		Content:        `{"event":"member_removed"}`,
		IsSystem:       true,
		TargetUserIDs:  []int64{100, 200, 400},
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))

	letters := deadLetters(t, producer)
	require.Len(t, letters, 1)
	require.Equal(t, "900", letters[0].Key)
	require.Contains(t, letters[0].Error, "broker unavailable")
}

func TestDeliveryConsumer_SystemMessageDeadLetterFailureStillAcknowledges(t *testing.T) {
	// The broker refuses everything, dead letters included. The source message
	// is still acknowledged rather than left to block the FIFO group; the loss
	// is logged.
	producer := &fakePushProducer{err: errors.New("broker down")}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{err: errors.New("logic unavailable")})

	event := events.TransferEvent{
		MessageID:      605,
		ConversationID: 900,
		MessageType:    "system",
		Content:        `{"event":"group_dismissed"}`,
		IsSystem:       true,
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))
	require.Empty(t, producer.messages)
}

// pushes returns everything the producer published except dead letters.
func pushes(producer *fakePushProducer) []rocketmq.Message {
	var out []rocketmq.Message
	for _, m := range producer.messages {
		if m.Topic != events.TopicDeadLetter {
			out = append(out, m)
		}
	}
	return out
}

func deadLetters(t *testing.T, producer *fakePushProducer) []events.DeadLetterEnvelope {
	t.Helper()

	var out []events.DeadLetterEnvelope
	for _, m := range producer.messages {
		if m.Topic != events.TopicDeadLetter {
			continue
		}

		var envelope events.DeadLetterEnvelope
		require.NoError(t, json.Unmarshal(m.Body, &envelope))
		out = append(out, envelope)
	}
	return out
}

func TestDeliveryConsumer_SystemMessageWithoutTargetsFallsBackToMembers(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "group",
	})

	event := events.TransferEvent{
		MessageID:      603,
		ConversationID: 900,
		MessageType:    "system",
		Content:        `{"event":"group_dismissed"}`,
		IsSystem:       true,
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))
	require.Len(t, producer.messages, 1)
	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 1)
	require.Equal(t, []int64{100, 200}, batch.Events[0].MemberIDs)
	require.Equal(t, "group", batch.Events[0].ConversationType)
	require.True(t, batch.Events[0].IsSystem)
}

type fakeFocusDirectory struct {
	mode        cache.FocusFanoutMode
	activeFocus int
	err         error
}

func (f *fakeFocusDirectory) ResolveGroupFanout(_ context.Context, _, _ int64, _ int) (cache.FocusFanoutMode, int, error) {
	return f.mode, f.activeFocus, f.err
}

func TestDeliveryConsumer_FocusDecisionOverridesMemberCount(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newDeliveryConsumerWithThreshold(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "group",
	}, 50)
	consumer.svcCtx.FocusDirectory = &fakeFocusDirectory{mode: cache.FocusFanoutCursor, activeFocus: 50}

	event := events.TransferEvent{MessageID: 701, SenderID: 100, ConversationID: 900, MessageType: "text", Content: "hi", ClientMsgID: "c-701", Timestamp: 1700000000000}
	require.NoError(t, consumer.Consume(context.Background(), "900", transferEventValue(t, event)))
	require.Empty(t, producer.messages, "a cursor decision wins even when the group is below the member threshold")

	members := make([]int64, 0, 60)
	for id := int64(100); id < 160; id++ {
		members = append(members, id)
	}
	writeProducer := &fakePushProducer{}
	writeConsumer := newDeliveryConsumerWithThreshold(writeProducer, &fakeConversationClient{
		memberIDs:        members,
		conversationType: "group",
	}, 50)
	writeConsumer.svcCtx.FocusDirectory = &fakeFocusDirectory{mode: cache.FocusFanoutWrite, activeFocus: 3}

	event = events.TransferEvent{MessageID: 702, SenderID: 100, ConversationID: 901, MessageType: "text", Content: "hi", ClientMsgID: "c-702", Timestamp: 1700000000001}
	require.NoError(t, writeConsumer.Consume(context.Background(), "901", transferEventValue(t, event)))
	require.NotEmpty(t, writeProducer.messages, "few focused devices keep write fan-out even for a large group")
}
