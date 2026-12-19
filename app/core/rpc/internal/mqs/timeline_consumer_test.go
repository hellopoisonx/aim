package mqs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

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

	push := decodePush(t, producer, 0)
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

	push := decodePush(t, producer, 0)
	require.Contains(t, push.TraceParent, "4bf92f3577b34da6a3ce929d0e0e4736")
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
