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
	dirty   []int64
	putErr  error
	markErr error
}

func (f *fakeTimelineWarmer) Put(_ context.Context, msg orm.Message) error {
	if f.putErr != nil {
		return f.putErr
	}

	f.puts = append(f.puts, msg)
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
}

func TestArchiveConsumer_DirectMessageDoesNotWarmWindow(t *testing.T) {
	store := &fakeArchiveStore{conversationType: "direct"}
	warmer := &fakeTimelineWarmer{}
	consumer := newTestArchiveConsumerWithWarmer(store, warmer)

	event := events.TransferEvent{MessageID: 12345, SenderID: 100, ConversationID: 200, MessageType: "text", Content: "hello direct"}

	require.NoError(t, consumer.Consume(context.Background(), "200", archiveEventValue(t, event)))
	require.Empty(t, warmer.puts, "a direct conversation keeps the write-fan-out push path")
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
