package service

import (
	"context"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/servicefakes"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTimelineStore(lastSeq int64, count int) *servicefakes.ConversationStore {
	store := servicefakes.NewConversationStore()
	store.Conversations[1] = orm.Conversation{
		ID:               1,
		ConversationType: "group",
		IsActive:         true,
		LastSeq:          lastSeq,
		CreatedAt:        time.Now(),
	}

	msgs := make([]orm.Message, 0, count)
	now := time.Now()
	for i := 1; i <= count; i++ {
		msgs = append(msgs, orm.Message{
			ID:             int64(i),
			ConversationID: 1,
			SenderID:       7,
			MessageType:    "text",
			Seq:            int64(i),
			Content:        []byte("msg"),
			CreatedAt:      now.Add(time.Duration(i) * time.Second),
		})
	}
	store.Messages[1] = msgs

	return store
}

func TestConversationService_GetConversationTimeline_ReadsFromStart(t *testing.T) {
	store := newTimelineStore(3, 3)
	svc := newTestConversationService(t, store, nil)

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 10)
	require.NoError(t, err)
	assert.Len(t, page.Messages, 3)
	assert.Equal(t, int64(1), page.Messages[0].Seq)
	assert.Equal(t, int64(3), page.Messages[2].Seq)
	assert.Equal(t, int64(3), page.NextCursor)
	assert.Equal(t, int64(3), page.LatestCursor)
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationTimeline_PartialPageReportsMore(t *testing.T) {
	store := newTimelineStore(5, 5)
	svc := newTestConversationService(t, store, nil)

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 2)
	require.NoError(t, err)
	assert.Len(t, page.Messages, 2)
	assert.Equal(t, int64(2), page.NextCursor)
	assert.Equal(t, int64(5), page.LatestCursor)
	assert.True(t, page.HasMore, "two of five messages returned: the client must pull again")
}

func TestConversationService_GetConversationTimeline_ForwardFromCursor(t *testing.T) {
	store := newTimelineStore(5, 5)
	svc := newTestConversationService(t, store, nil)

	page, err := svc.GetConversationTimeline(context.Background(), 1, 3, 10)
	require.NoError(t, err)
	require.Len(t, page.Messages, 2)
	assert.Equal(t, int64(4), page.Messages[0].Seq)
	assert.Equal(t, int64(5), page.NextCursor)
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationTimeline_EmptyPageKeepsCursor(t *testing.T) {
	store := newTimelineStore(5, 5)
	svc := newTestConversationService(t, store, nil)

	page, err := svc.GetConversationTimeline(context.Background(), 1, 5, 10)
	require.NoError(t, err)
	assert.Empty(t, page.Messages)
	assert.Equal(t, int64(5), page.NextCursor)
	assert.Equal(t, int64(5), page.LatestCursor)
	assert.False(t, page.HasMore)

	page, err = svc.GetConversationTimeline(context.Background(), 1, 9, 10)
	require.NoError(t, err)
	assert.Empty(t, page.Messages)
	assert.Equal(t, int64(9), page.NextCursor, "an empty page reports the cursor it was given")
	assert.Equal(t, int64(5), page.LatestCursor)
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationTimeline_EmptyConversation(t *testing.T) {
	store := newTimelineStore(0, 0)
	svc := newTestConversationService(t, store, nil)

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, page.Messages)
	assert.Zero(t, page.NextCursor)
	assert.Zero(t, page.LatestCursor)
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationTimeline_LatestCursorBypassesCache(t *testing.T) {
	store := newTimelineStore(3, 3)

	manager := sharedcache.NewCacheManager(nil, "")
	t.Cleanup(manager.Close)
	convCache := sharedcache.MustTyped[orm.Conversation](manager, sharedcache.NameConversation, time.Minute, 0, 16)
	stale := store.Conversations[1]
	stale.LastSeq = 1
	require.NoError(t, convCache.Set(context.Background(), sharedcache.ConversationKey(1), stale))

	svc := newTestConversationService(t, store, nil, WithConversationCaches(convCache, nil))

	page, err := svc.GetConversationTimeline(context.Background(), 1, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(3), page.LatestCursor, "a cached conversations row would report a stale last_seq")
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationTimeline_Validation(t *testing.T) {
	store := newTimelineStore(1, 1)
	svc := newTestConversationService(t, store, nil)

	_, err := svc.GetConversationTimeline(context.Background(), 0, 0, 10)
	require.Error(t, err)
	var codeErr *errorx.CodeError
	require.ErrorAs(t, err, &codeErr)
	assert.Equal(t, errorx.CodeBadInput, codeErr.Code)

	_, err = svc.GetConversationTimeline(context.Background(), 1, -1, 10)
	require.Error(t, err)
	require.ErrorAs(t, err, &codeErr)
	assert.Equal(t, errorx.CodeBadInput, codeErr.Code)
}

func TestConversationService_GetConversationTimeline_ConversationNotFound(t *testing.T) {
	store := servicefakes.NewConversationStore()
	svc := newTestConversationService(t, store, nil)

	_, err := svc.GetConversationTimeline(context.Background(), 999, 0, 10)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrConversationNotFound)
}
