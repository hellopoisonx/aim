package mqs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/cache"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	tracesdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func newTimelineConsumer(producer *fakePushProducer, conversation *fakeConversationClient, threshold int) *TimelineConsumer {
	svcCtx := &svc.ServiceContext{}
	if conversation != nil {
		svcCtx.LogicConversationClient = conversation
	}
	svcCtx.Config.GroupFanoutThreshold = threshold

	consumer := NewTimelineConsumer(context.Background(), svcCtx)
	consumer.push = producer
	consumer.topic = events.TopicGatewayPush

	return consumer
}

func timelineEventValue(t *testing.T, event events.TimelineEvent) string {
	t.Helper()

	value, err := json.Marshal(event)
	require.NoError(t, err)

	return string(value)
}

func TestTimelineConsumer_LargeGroupPublishesCursorOnly(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}, 3)

	event := events.TimelineEvent{
		ConversationID: 900,
		Seq:            42,
		MessageID:      555,
		SenderID:       100,
		MessageType:    "text",
		SentAt:         1700000000000,
		DeviceID:       "sender-device",
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))
	require.Len(t, producer.messages, 1)

	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 1)
	push := batch.Events[0]
	require.Equal(t, int64(42), push.TimelineCursor)
	require.Empty(t, push.Content, "a cursor push never carries the message body")
	require.Zero(t, push.TargetUserID)
	require.Equal(t, []int64{100, 200, 300}, push.MemberIDs)
	require.Equal(t, "group", push.ConversationType)
	require.Equal(t, int64(555), push.MessageID)
	require.Equal(t, int64(100), push.SenderID)
	require.Equal(t, "text", push.MessageType)
	require.Equal(t, int64(1700000000000), push.SentAt)
	require.Equal(t, "sender-device", push.SourceDeviceID)

	require.Equal(t, "900", producer.messages[0].Key)
	require.Equal(t, "900", producer.messages[0].ShardingKey, "the conversation id keeps the topic ordered")
	require.Equal(t, events.TopicGatewayPush, producer.messages[0].Topic)
}

func TestTimelineConsumer_SplitsNodesAndPublishesOffline(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}, 3)
	consumer.svcCtx.PresenceStore = fakePresenceStore{
		online: map[int64]bool{100: true, 200: true, 300: false},
		nodes: map[int64][]string{
			100: {"node-a"},
			200: {"node-b"},
			300: {"node-a"},
		},
	}

	event := events.TimelineEvent{ConversationID: 901, Seq: 7, MessageID: 560, SenderID: 100, MessageType: "text", SentAt: 1700000000001}

	require.NoError(t, consumer.Consume(context.Background(), "901", timelineEventValue(t, event)))
	require.Len(t, producer.messages, 3, "two node batches plus one offline event")

	require.Equal(t, "node-a", producer.messages[0].Tag)
	require.Equal(t, events.TopicGatewayPush, producer.messages[0].Topic)
	require.Equal(t, events.TopicGatewayPush, producer.messages[1].Topic)
	require.Equal(t, "node-b", producer.messages[1].Tag)
	require.Equal(t, events.TopicOfflinePush, producer.messages[2].Topic)

	batchA := decodeBatch(t, producer, 0)
	require.Equal(t, "node-a", batchA.GatewayNodeID)
	require.Len(t, batchA.Events, 1)
	require.Equal(t, []int64{100}, batchA.Events[0].MemberIDs)
	require.Equal(t, int64(7), batchA.Events[0].TimelineCursor)

	batchB := decodeBatch(t, producer, 1)
	require.Equal(t, "node-b", batchB.GatewayNodeID)
	require.Equal(t, []int64{200}, batchB.Events[0].MemberIDs)

	offline := decodeOffline(t, producer, 2)
	require.Equal(t, int64(300), offline.TargetUserID)
	require.Equal(t, int64(7), offline.TimelineCursor)
	require.Equal(t, int64(560), offline.MessageID)
	require.Empty(t, offline.Content)
}

func TestTimelineConsumer_SmallGroupSkipsCursorPush(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "group",
	}, 3)

	event := events.TimelineEvent{ConversationID: 900, Seq: 1, MessageID: 555, SenderID: 100, MessageType: "text"}

	require.NoError(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))
	require.Empty(t, producer.messages, "a group below the threshold already received the body from DeliveryConsumer")
}

func TestTimelineConsumer_DirectConversationSkipsCursorPush(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "direct",
	}, 1)

	event := events.TimelineEvent{ConversationID: 901, Seq: 1, MessageID: 555, SenderID: 100, MessageType: "text"}

	require.NoError(t, consumer.Consume(context.Background(), "901", timelineEventValue(t, event)))
	require.Empty(t, producer.messages)
}

func TestTimelineConsumer_PublishFailureIsReturned(t *testing.T) {
	producer := &fakePushProducer{err: errors.New("broker unavailable")}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}, 3)

	event := events.TimelineEvent{ConversationID: 900, Seq: 1, MessageID: 555, SenderID: 100, MessageType: "text"}

	require.Error(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))
}

func TestTimelineConsumer_MemberLookupFailurePublishesNothing(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{err: errors.New("logic unavailable")}, 3)

	event := events.TimelineEvent{ConversationID: 900, Seq: 1, MessageID: 555, SenderID: 100, MessageType: "text"}

	require.Error(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))
	require.Empty(t, producer.messages)
}

func TestTimelineConsumer_UndecodablePayloadIsDropped(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, nil, 3)

	require.NoError(t, consumer.Consume(context.Background(), "900", "invalid json{"))
	require.Empty(t, producer.messages)
}

func TestTimelineConsumer_WithoutProducerDropsEvent(t *testing.T) {
	svcCtx := &svc.ServiceContext{
		LogicConversationClient: &fakeConversationClient{
			memberIDs:        []int64{100, 200, 300},
			conversationType: "group",
		},
	}
	svcCtx.Config.GroupFanoutThreshold = 3

	consumer := NewTimelineConsumer(context.Background(), svcCtx)

	event := events.TimelineEvent{ConversationID: 900, Seq: 1, MessageID: 555, SenderID: 100, MessageType: "text"}

	require.NoError(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))
}

func TestTimelineConsumer_PropagatesTraceContext(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}, 3)

	event := events.TimelineEvent{
		TraceContextFields: tracing.TraceContextFields{TraceParent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		ConversationID:     900,
		Seq:                1,
		MessageID:          555,
		SenderID:           100,
		MessageType:        "text",
	}

	require.NoError(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))
	require.Len(t, producer.messages, 1)

	batch := decodeBatch(t, producer, 0)
	require.Len(t, batch.Events, 1)
	require.Contains(t, batch.Events[0].TraceParent, "4bf92f3577b34da6a3ce929d0e0e4736")
}

func TestTimelineConsumer_PublishFailureRecordsSpanError(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tp := tracesdk.NewTracerProvider(tracesdk.WithSpanProcessor(spans))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	producer := &fakePushProducer{err: errors.New("broker unavailable")}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}, 3)

	event := events.TimelineEvent{ConversationID: 900, Seq: 1, MessageID: 555, SenderID: 100, MessageType: "text"}
	require.Error(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))

	ended := spans.Ended()
	require.NotEmpty(t, ended)
	require.NotEmpty(t, ended[0].Events())
}

func TestTimelineConsumer_SystemMessageIsLeftToDeliveryConsumer(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}, 3)

	event := events.TimelineEvent{ConversationID: 900, Seq: 2, MessageID: 555, SenderID: 0, MessageType: "system"}

	require.NoError(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))
	require.Empty(t, producer.messages, "a system message is already pushed as a full body to its explicit targets")
}

func TestTimelineConsumer_FocusDecisionOverridesMemberCount(t *testing.T) {
	producer := &fakePushProducer{}
	consumer := newTimelineConsumer(producer, &fakeConversationClient{
		memberIDs:        []int64{100, 200},
		conversationType: "group",
	}, 50)
	consumer.svcCtx.FocusDirectory = &fakeFocusDirectory{mode: cache.FocusFanoutCursor, activeFocus: 50}

	event := events.TimelineEvent{ConversationID: 900, Seq: 5, MessageID: 703, SenderID: 100, MessageType: "text", SentAt: 1700000000000}
	require.NoError(t, consumer.Consume(context.Background(), "900", timelineEventValue(t, event)))
	require.NotEmpty(t, producer.messages, "a cursor decision pushes a cursor even when the group is below the member threshold")

	writeProducer := &fakePushProducer{}
	writeClient := &fakeConversationClient{
		memberIDs:        []int64{100, 200, 300},
		conversationType: "group",
	}
	writeConsumer := newTimelineConsumer(writeProducer, writeClient, 3)
	writeConsumer.svcCtx.FocusDirectory = &fakeFocusDirectory{mode: cache.FocusFanoutWrite, activeFocus: 2}

	event = events.TimelineEvent{ConversationID: 901, Seq: 6, MessageID: 704, SenderID: 100, MessageType: "text", SentAt: 1700000000001}
	require.NoError(t, writeConsumer.Consume(context.Background(), "901", timelineEventValue(t, event)))
	require.Empty(t, writeProducer.messages, "few focused devices skip the cursor even when the group is at the member threshold")
	require.Zero(t, writeClient.calls, "write fan-out skips the member lookup entirely")
}
