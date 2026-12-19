package service

import (
	"context"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTimelineCache is an in-memory timeline window.
type fakeTimelineCache struct {
	messages map[int64][]orm.Message
	dirty    map[int64]bool
	puts     []orm.Message
	putErr   error
}

func newFakeTimelineCache() *fakeTimelineCache {
	return &fakeTimelineCache{
		messages: make(map[int64][]orm.Message),
		dirty:    make(map[int64]bool),
	}
}

func (f *fakeTimelineCache) Put(_ context.Context, msg orm.Message) error {
	if f.putErr != nil {
		return f.putErr
	}

	f.puts = append(f.puts, msg)
	f.messages[msg.ConversationID] = append(f.messages[msg.ConversationID], msg)
	return nil
}

func (f *fakeTimelineCache) Range(_ context.Context, conversationID int64, afterSeq int64, limit int32) ([]orm.Message, int64, error) {
	stored := f.messages[conversationID]
	var newest int64
	page := make([]orm.Message, 0, limit)
	for _, msg := range stored {
		if msg.Seq > newest {
			newest = msg.Seq
		}
		if msg.Seq <= afterSeq {
			continue
		}
		if int32(len(page)) >= limit {
			continue
		}
		page = append(page, msg)
	}

	return page, newest, nil
}

func (f *fakeTimelineCache) MarkDirty(_ context.Context, conversationID int64) error {
	f.dirty[conversationID] = true
	return nil
}

func (f *fakeTimelineCache) IsDirty(_ context.Context, conversationID int64) (bool, error) {
	return f.dirty[conversationID], nil
}

func TestConversationService_GetConversationTimeline_ServesWindow(t *testing.T) {
	store := newTimelineStore(3, 3)
	cache := newFakeTimelineCache()
	for _, msg := range store.Messages[1] {
		require.NoError(t, cache.Put(context.Background(), msg))
	}

	svc := newTestConversationService(t, store, nil, WithTimelineCache(cache))

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Messages, 3)
	assert.Equal(t, int64(1), page.Messages[0].Seq)
	assert.Equal(t, int64(3), page.NextCursor)
	assert.Equal(t, int64(3), page.LatestCursor)
	assert.True(t, page.HasMore, "a window hit stays open: the database may hold a message the window does not know yet")
}

func TestConversationService_GetConversationTimeline_WindowGapFallsBackToStore(t *testing.T) {
	store := newTimelineStore(3, 3)
	cache := newFakeTimelineCache()
	// The window lost the second message.
	require.NoError(t, cache.Put(context.Background(), store.Messages[1][0]))
	require.NoError(t, cache.Put(context.Background(), store.Messages[1][2]))

	svc := newTestConversationService(t, store, nil, WithTimelineCache(cache))

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Messages, 3, "a hole in the window must be read from the database")
	assert.Equal(t, int64(3), page.NextCursor)
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationTimeline_DirtyWindowFallsBackToStore(t *testing.T) {
	store := newTimelineStore(3, 3)
	cache := newFakeTimelineCache()
	for _, msg := range store.Messages[1] {
		require.NoError(t, cache.Put(context.Background(), msg))
	}
	require.NoError(t, cache.MarkDirty(context.Background(), 1))

	svc := newTestConversationService(t, store, nil, WithTimelineCache(cache))

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Messages, 3)
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationTimeline_DatabaseReadWarmsWindow(t *testing.T) {
	store := newTimelineStore(3, 3)
	cache := newFakeTimelineCache()

	svc := newTestConversationService(t, store, nil, WithTimelineCache(cache))

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Messages, 3)
	assert.Len(t, cache.puts, 3, "the database read warms the window for the next member")
}

func TestConversationService_GetConversationTimeline_WindowFailureFallsBackToStore(t *testing.T) {
	store := newTimelineStore(2, 2)
	cache := newFakeTimelineCache()
	cache.putErr = errors.New("redis down")

	svc := newTestConversationService(t, store, nil, WithTimelineCache(cache))

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Messages, 2, "a broken window must not fail the read")
	assert.True(t, cache.dirty[1], "a failed warm marks the conversation dirty")
}
