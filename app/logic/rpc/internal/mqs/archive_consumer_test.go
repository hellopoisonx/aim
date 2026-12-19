package mqs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/shared/events"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	tracesdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// --- Fake pool for testing ---

type fakeArchiveStore struct {
	err              error
	calls            []orm.Message
	traceID          trace.TraceID
	conversationType string
	seqByMessageID   map[int64]int64
}

func (f *fakeArchiveStore) ArchiveMessage(ctx context.Context, message orm.Message) (int64, string, error) {
	f.calls = append(f.calls, message)
	f.traceID = trace.SpanContextFromContext(ctx).TraceID()
	if f.err != nil {
		return 0, "", f.err
	}
	if f.seqByMessageID == nil {
		f.seqByMessageID = make(map[int64]int64)
	}
	// A redelivered message returns the seq it already has, like the real DAO.
	if seq, ok := f.seqByMessageID[message.ID]; ok {
		return seq, f.conversationType, nil
	}
	seq := int64(len(f.seqByMessageID) + 1)
	f.seqByMessageID[message.ID] = seq
	return seq, f.conversationType, nil
}

type fakeTimelinePublisher struct {
	messages []rocketmq.Message
	err      error
}

func (f *fakeTimelinePublisher) Publish(_ context.Context, message rocketmq.Message) error {
	f.messages = append(f.messages, message)
	return f.err
}

// --- Test helpers ---

func newTestServiceContextWithDBNil() *svc.ServiceContext {
	return &svc.ServiceContext{
		Config: config.Config{
			ArchiveConsumerConf: rocketmq.ConsumerConf{EndpointConf: rocketmq.EndpointConf{Endpoint: "127.0.0.1:8081"}, Concurrency: 1},
		},
	}
}

func newTestArchiveConsumer(store *fakeArchiveStore) *ArchiveConsumer {
	return &ArchiveConsumer{store: store}
}

// --- Test cases ---

func TestArchiveConsumer_Consume_DBNil_Skips(t *testing.T) {
	svcCtx := newTestServiceContextWithDBNil()
	consumer := NewArchiveConsumer(context.Background(), svcCtx)

	event := events.TransferEvent{
		MessageID:      12345,
		SenderID:       100,
		ConversationID: 200,
		MessageType:    "text",
		Content:        "hello world",
		ClientMsgID:    "client-msg-1",
		Mentions:       []string{"alice", "bob"},
		Timestamp:      1700000000000,
	}
	value, err := json.Marshal(event)
	require.NoError(t, err)

	err = consumer.Consume(context.Background(), "200", string(value))
	require.NoError(t, err)
}

// When DB is nil, the consumer returns early (skip).
// This is correct behavior - the consumer gracefully degrades when no DB is configured.
// The invalid JSON error path requires a non-nil DB, which would be tested
// in integration tests with a real database connection.
func TestArchiveConsumer_Consume_InvalidJSON_DBNil(t *testing.T) {
	svcCtx := newTestServiceContextWithDBNil()
	consumer := NewArchiveConsumer(context.Background(), svcCtx)

	err := consumer.Consume(context.Background(), "200", "invalid json{")
	require.NoError(t, err)
}

func TestArchiveConsumer_Consume_ValidEvent(t *testing.T) {
	store := &fakeArchiveStore{}
	consumer := newTestArchiveConsumer(store)

	event := events.TransferEvent{
		MessageID:      12345,
		SenderID:       100,
		ConversationID: 200,
		MessageType:    "text",
		Content:        "hello world",
		ClientMsgID:    "client-msg-1",
		Mentions:       []string{"alice", "bob"},
		Timestamp:      1700000000000,
	}
	value, err := json.Marshal(event)
	require.NoError(t, err)

	err = consumer.Consume(context.Background(), "200", string(value))
	require.NoError(t, err)
	require.Len(t, store.calls, 1)
}

func TestArchiveConsumer_Consume_PropagatesTraceContext(t *testing.T) {
	store := &fakeArchiveStore{}
	consumer := newTestArchiveConsumer(store)
	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	require.NoError(t, err)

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
	value, err := json.Marshal(event)
	require.NoError(t, err)

	err = consumer.Consume(context.Background(), "200", string(value))
	require.NoError(t, err)
	require.Len(t, store.calls, 1)
	require.Equal(t, traceID, store.traceID)
}

func TestArchiveConsumer_Consume_EmptyClientMsgID(t *testing.T) {
	store := &fakeArchiveStore{}
	consumer := newTestArchiveConsumer(store)

	event := events.TransferEvent{
		MessageID:      12345,
		SenderID:       100,
		ConversationID: 200,
		MessageType:    "text",
		Content:        "hello",
		ClientMsgID:    "",
		Timestamp:      1700000000000,
	}
	value, err := json.Marshal(event)
	require.NoError(t, err)

	err = consumer.Consume(context.Background(), "200", string(value))
	require.NoError(t, err)
	require.Len(t, store.calls, 1)
}

func TestArchiveConsumer_Consume_NoMentions(t *testing.T) {
	store := &fakeArchiveStore{}
	consumer := newTestArchiveConsumer(store)

	event := events.TransferEvent{
		MessageID:      12345,
		SenderID:       100,
		ConversationID: 200,
		MessageType:    "text",
		Content:        "no mentions",
		ClientMsgID:    "client-1",
		Mentions:       []string{},
		Timestamp:      1700000000000,
	}
	value, err := json.Marshal(event)
	require.NoError(t, err)

	err = consumer.Consume(context.Background(), "200", string(value))
	require.NoError(t, err)
	require.Len(t, store.calls, 1)
}

func TestArchiveConsumer_Consume_MultipleMessages(t *testing.T) {
	store := &fakeArchiveStore{}
	consumer := newTestArchiveConsumer(store)

	event1 := events.TransferEvent{
		MessageID:      1,
		SenderID:       10,
		ConversationID: 100,
		MessageType:    "text",
		Content:        "msg1",
		ClientMsgID:    "c1",
		Timestamp:      1000,
	}
	value1, _ := json.Marshal(event1)
	err := consumer.Consume(context.Background(), "100", string(value1))
	require.NoError(t, err)

	event2 := events.TransferEvent{
		MessageID:      2,
		SenderID:       20,
		ConversationID: 200,
		MessageType:    "text",
		Content:        "msg2",
		ClientMsgID:    "c2",
		Timestamp:      2000,
	}
	value2, _ := json.Marshal(event2)
	err = consumer.Consume(context.Background(), "200", string(value2))
	require.NoError(t, err)

	require.Len(t, store.calls, 2)
}

func TestArchiveConsumer_Consume_DBInsertError(t *testing.T) {
	store := &fakeArchiveStore{err: errors.New("database error")}
	consumer := newTestArchiveConsumer(store)

	event := events.TransferEvent{
		MessageID:      12345,
		SenderID:       100,
		ConversationID: 200,
		MessageType:    "text",
		Content:        "hello",
		ClientMsgID:    "client-1",
		Timestamp:      1700000000000,
	}
	value, err := json.Marshal(event)
	require.NoError(t, err)

	err = consumer.Consume(context.Background(), "200", string(value))
	require.Error(t, err)
	require.Contains(t, err.Error(), "database error")
}

func TestArchiveConsumer_Consume_RecordsSpanError(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tp := tracesdk.NewTracerProvider(tracesdk.WithSpanProcessor(spans))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	store := &fakeArchiveStore{err: errors.New("database error")}
	consumer := newTestArchiveConsumer(store)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello", ClientMsgID: "client-1", Timestamp: 1700000000000}
	value, err := json.Marshal(event)
	require.NoError(t, err)

	err = consumer.Consume(context.Background(), "200", string(value))
	require.Error(t, err)

	ended := spans.Ended()
	require.NotEmpty(t, ended)
	require.NotEmpty(t, ended[0].Events())
}

func TestArchiveConsumer_Consume_InvalidJSON(t *testing.T) {
	store := &fakeArchiveStore{}
	consumer := newTestArchiveConsumer(store)

	// Undecodable payloads are dropped so the partition keeps moving.
	err := consumer.Consume(context.Background(), "200", "invalid json{")
	require.NoError(t, err)
}

// TestArchiveConsumer_TransferEventFields verifies the events.TransferEvent struct
// has all the fields needed by the consumer.
func TestArchiveConsumer_TransferEventFields(t *testing.T) {
	event := events.TransferEvent{
		MessageID:      12345,
		SenderID:       100,
		DeviceID:       "device-abc",
		ConversationID: 200,
		MessageType:    "text",
		Content:        "hello world",
		ClientMsgID:    "client-msg-1",
		Mentions:       []string{"alice", "bob"},
		Timestamp:      1700000000000,
	}

	require.Equal(t, int64(12345), event.MessageID)
	require.Equal(t, int64(100), event.SenderID)
	require.Equal(t, "device-abc", event.DeviceID)
	require.Equal(t, int64(200), event.ConversationID)
	require.Equal(t, "text", event.MessageType)
	require.Equal(t, "hello world", event.Content)
	require.Equal(t, "client-msg-1", event.ClientMsgID)
	require.Equal(t, []string{"alice", "bob"}, event.Mentions)
	require.Equal(t, int64(1700000000000), event.Timestamp)
}

// --- Consumers registration test ---

func TestConsumers_ReturnsQueueService(t *testing.T) {
	svcCtx := &svc.ServiceContext{
		Config: config.Config{
			ArchiveConsumerConf: rocketmq.ConsumerConf{EndpointConf: rocketmq.EndpointConf{Endpoint: "127.0.0.1:8081"}, Group: "test-group", Topic: "test-topic", Concurrency: 1},
		},
	}

	services := Consumers(context.Background(), svcCtx)
	require.Len(t, services, 1)
}

func TestConsumers_ReturnsTwoQueuesWhenBothConfigsSet(t *testing.T) {
	svcCtx := &svc.ServiceContext{
		Config: config.Config{
			ArchiveConsumerConf:     rocketmq.ConsumerConf{EndpointConf: rocketmq.EndpointConf{Endpoint: "127.0.0.1:8081"}, Group: "test-group-archive", Topic: "test-topic-archive", Concurrency: 1},
			UserCreatedConsumerConf: rocketmq.ConsumerConf{EndpointConf: rocketmq.EndpointConf{Endpoint: "127.0.0.1:8081"}, Group: "test-group-user-created", Topic: "test-topic-user-created", Concurrency: 1},
		},
	}

	services := Consumers(context.Background(), svcCtx)
	require.Len(t, services, 2)
}

func TestConsumers_ReturnsOneQueueWhenUserCreatedNotConfigured(t *testing.T) {
	svcCtx := &svc.ServiceContext{
		Config: config.Config{
			ArchiveConsumerConf: rocketmq.ConsumerConf{EndpointConf: rocketmq.EndpointConf{Endpoint: "127.0.0.1:8081"}, Group: "test-group", Topic: "test-topic", Concurrency: 1},
			// UserCreatedConsumerConf not set
		},
	}

	services := Consumers(context.Background(), svcCtx)
	require.Len(t, services, 1)
}

func TestNewArchiveConsumer(t *testing.T) {
	svcCtx := newTestServiceContextWithDBNil()
	consumer := NewArchiveConsumer(context.Background(), svcCtx)
	require.NotNil(t, consumer)
	require.Nil(t, consumer.store)
}

func newTestArchiveConsumerWithTimeline(store *fakeArchiveStore, publisher *fakeTimelinePublisher) *ArchiveConsumer {
	return &ArchiveConsumer{store: store, publish: publisher, topic: events.TopicTimelineEvents}
}

func archiveEventValue(t *testing.T, event events.TransferEvent) string {
	t.Helper()

	value, err := json.Marshal(event)
	require.NoError(t, err)

	return string(value)
}

func TestArchiveConsumer_GroupMessagePublishesTimelineEvent(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "group"}
	publisher := &fakeTimelinePublisher{}
	consumer := newTestArchiveConsumerWithTimeline(store, publisher)

	event := events.TransferEvent{
		TraceContextFields: tracing.TraceContextFields{TraceParent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		MessageID:          12345,
		SenderID:           100,
		DeviceID:           "sender-device",
		ConversationID:     200,
		MessageType:        "text",
		Content:            "hello group",
		ClientMsgID:        "client-msg-1",
		Timestamp:          1700000000000,
	}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)))
	require.Len(t, publisher.messages, 1)

	published := publisher.messages[0]
	require.Equal(t, events.TopicTimelineEvents, published.Topic)
	require.Equal(t, "200", published.Key)

	var timeline events.TimelineEvent
	require.NoError(t, json.Unmarshal(published.Body, &timeline))
	require.Equal(t, int64(200), timeline.ConversationID)
	require.Equal(t, int64(1), timeline.Seq, "the event names the seq the archive transaction allocated")
	require.Equal(t, int64(12345), timeline.MessageID)
	require.Equal(t, int64(100), timeline.SenderID)
	require.Equal(t, "text", timeline.MessageType)
	require.Equal(t, int64(1700000000000), timeline.SentAt)
	require.Equal(t, "sender-device", timeline.DeviceID)
	require.Contains(t, timeline.TraceParent, "4bf92f3577b34da6a3ce929d0e0e4736")
}

func TestArchiveConsumer_DirectMessageSkipsTimelineEvent(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "direct"}
	publisher := &fakeTimelinePublisher{}
	consumer := newTestArchiveConsumerWithTimeline(store, publisher)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello direct", ClientMsgID: "client-msg-1"}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)))
	require.Len(t, store.calls, 1)
	require.Empty(t, publisher.messages, "direct conversations keep the write-fan-out push path")
}

func TestArchiveConsumer_TimelinePublishFailureIsReturned(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "group"}
	publisher := &fakeTimelinePublisher{err: errors.New("broker unavailable")}
	consumer := newTestArchiveConsumerWithTimeline(store, publisher)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello group", ClientMsgID: "client-msg-1"}

	require.Error(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)))
	require.Len(t, store.calls, 1, "the message stays archived; the broker redelivers and the insert is idempotent")
}

func TestArchiveConsumer_GroupMessageWithoutPublisherSkipsTimelineEvent(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "group"}
	consumer := newTestArchiveConsumer(store)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello group", ClientMsgID: "client-msg-1"}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)))
	require.Len(t, store.calls, 1)
}

func TestArchiveConsumer_RedeliveredMessageReusesArchivedSeq(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "group"}
	publisher := &fakeTimelinePublisher{}
	consumer := newTestArchiveConsumerWithTimeline(store, publisher)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello group", ClientMsgID: "client-msg-1"}
	value := archiveEventValue(t, event)

	require.NoError(t, consumer.Consume(context.Background(), "200", value))
	require.NoError(t, consumer.Consume(context.Background(), "200", value))

	require.Len(t, publisher.messages, 2, "the redelivery republishes the event")

	var first, second events.TimelineEvent
	require.NoError(t, json.Unmarshal(publisher.messages[0].Body, &first))
	require.NoError(t, json.Unmarshal(publisher.messages[1].Body, &second))
	require.Equal(t, first.Seq, second.Seq, "a redelivery must not allocate a second seq")
}
