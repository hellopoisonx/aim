package mqs

import (
	"context"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/stretchr/testify/require"
)

// fakeTimelineWarmer records the messages the archive step warms.
type fakeTimelineWarmer struct {
	puts    []orm.Message
	latest  map[int64]int64
	dirty   []int64
	putErr  error
	setErr  error
	markErr error
}

func (f *fakeTimelineWarmer) Put(_ context.Context, msg orm.Message) error {
	if f.putErr != nil {
		return f.putErr
	}

	f.puts = append(f.puts, msg)
	return nil
}
func (f *fakeTimelineWarmer) SetLatest(_ context.Context, conversationID int64, seq int64) error {
	if f.setErr != nil {
		return f.setErr
	}
	if f.latest == nil {
		f.latest = make(map[int64]int64)
	}
	if seq > f.latest[conversationID] {
		f.latest[conversationID] = seq
	}
	return nil
}

func (f *fakeTimelineWarmer) MarkDirty(_ context.Context, conversationID int64) error {
	f.dirty = append(f.dirty, conversationID)
	return f.markErr
}

func newTestArchiveConsumerWithWarmer(store *fakeArchiveStore, warmer *fakeTimelineWarmer) *ArchiveConsumer {
	return &ArchiveConsumer{store: store, warmer: warmer}
}

func TestArchiveConsumer_GroupMessageWarmsTimelineWindow(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "group"}
	warmer := &fakeTimelineWarmer{}
	consumer := newTestArchiveConsumerWithWarmer(store, warmer)

	event := events.TransferEvent{
		MessageID:      12345,
		SenderID:       100,
		ConversationID: 200,
		MessageType:    "text",
		Content:        "hello group",
		ClientMsgID:    "client-msg-1",
	}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)))
	require.Len(t, warmer.puts, 1)

	warmed := warmer.puts[0]
	require.Equal(t, int64(12345), warmed.ID)
	require.Equal(t, int64(200), warmed.ConversationID)
	require.Equal(t, int64(1), warmed.Seq, "the window entry carries the seq the archive transaction allocated")
	require.False(t, warmed.CreatedAt.IsZero(), "the window entry carries the archive timestamp")
	require.Equal(t, store.calls[0].CreatedAt.UnixMilli(), warmed.CreatedAt.UnixMilli(),
		"the window entry and the stored row share one created_at")
	require.Equal(t, int64(1), warmer.latest[200], "the archive step records the high-water mark")
}

func TestArchiveConsumer_DirectMessageWarmsWindowWithoutTimelineEvent(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "direct"}
	warmer := &fakeTimelineWarmer{}
	publisher := &fakeTimelinePublisher{}
	consumer := &ArchiveConsumer{store: store, warmer: warmer, publish: publisher, topic: "aim-timeline-events"}

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello direct"}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)))
	require.Len(t, warmer.puts, 1, "a direct conversation warms the window too so the high-water mark stays honest")
	require.Equal(t, int64(1), warmer.latest[200])
	require.Empty(t, publisher.messages, "a direct conversation keeps the write-fan-out push path")
}

func TestArchiveConsumer_WarmFailureMarksConversationDirty(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "group"}
	warmer := &fakeTimelineWarmer{putErr: errors.New("redis down")}
	consumer := newTestArchiveConsumerWithWarmer(store, warmer)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello group"}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)),
		"a failed warm must not fail the archive")
	require.Equal(t, []int64{200}, warmer.dirty)
}

func TestArchiveConsumer_HighWaterFailureMarksConversationDirty(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "group"}
	warmer := &fakeTimelineWarmer{setErr: errors.New("redis down")}
	consumer := newTestArchiveConsumerWithWarmer(store, warmer)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello group"}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)),
		"a failed high-water write must not fail the archive")
	require.Equal(t, []int64{200}, warmer.dirty)
}

func TestArchiveConsumer_SystemMessageUsesTheSameArchivePath(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "group"}
	warmer := &fakeTimelineWarmer{}
	publisher := &fakeTimelinePublisher{}
	consumer := &ArchiveConsumer{store: store, warmer: warmer, publish: publisher, topic: "aim-timeline-events"}

	event := events.TransferEvent{
		MessageID:      12345,
		ConversationID: 200,
		SenderID:       0,
		MessageType:    "system",
		Content:        `{"event":"member_joined"}`,
		Timestamp:      1700000000000,
		IsSystem:       true,
		TargetUserIDs:  []int64{100, 200},
	}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)))
	require.Len(t, store.calls, 1, "a system message is archived by the shared archive handler")
	require.Equal(t, "system", store.calls[0].MessageType)
	require.Equal(t, int64(0), store.calls[0].SenderID)
	require.Len(t, warmer.puts, 1, "a system message warms the timeline window like a user message")
	require.Equal(t, int64(1), warmer.latest[200])
	require.Len(t, publisher.messages, 1, "a group system message publishes a timeline event")
}
