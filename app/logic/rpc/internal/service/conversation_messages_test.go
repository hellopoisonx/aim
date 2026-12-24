package service

import (
	"context"
	"testing"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func messageIDs(msgs []orm.Message) []int64 {
	ids := make([]int64, 0, len(msgs))
	for _, msg := range msgs {
		ids = append(ids, msg.ID)
	}
	return ids
}

func TestConversationService_GetConversationMessages_BackwardPages(t *testing.T) {
	store := newTimelineStore(5, 5)
	svc := newTestConversationService(t, store, nil)
	ctx := context.Background()

	page, err := svc.GetConversationMessages(ctx, 1, MessageDirectionBackward, 0, 2)
	require.NoError(t, err)
	assert.Equal(t, []int64{4, 5}, messageIDs(page.Messages), "the newest page is returned in seq ASC order")
	assert.Equal(t, int64(4), page.NextCursorID)
	assert.True(t, page.HasMore)

	page, err = svc.GetConversationMessages(ctx, 1, MessageDirectionBackward, 4, 2)
	require.NoError(t, err)
	assert.Equal(t, []int64{2, 3}, messageIDs(page.Messages))
	assert.Equal(t, int64(2), page.NextCursorID)
	assert.True(t, page.HasMore)

	page, err = svc.GetConversationMessages(ctx, 1, MessageDirectionBackward, 2, 2)
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, messageIDs(page.Messages))
	assert.Equal(t, int64(1), page.NextCursorID)
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationMessages_ForwardPages(t *testing.T) {
	store := newTimelineStore(5, 5)
	svc := newTestConversationService(t, store, nil)
	ctx := context.Background()

	page, err := svc.GetConversationMessages(ctx, 1, MessageDirectionForward, 0, 2)
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2}, messageIDs(page.Messages))
	assert.Equal(t, int64(2), page.NextCursorID)
	assert.True(t, page.HasMore)

	page, err = svc.GetConversationMessages(ctx, 1, MessageDirectionForward, 2, 2)
	require.NoError(t, err)
	assert.Equal(t, []int64{3, 4}, messageIDs(page.Messages))
	assert.Equal(t, int64(4), page.NextCursorID)
	assert.True(t, page.HasMore)

	page, err = svc.GetConversationMessages(ctx, 1, MessageDirectionForward, 4, 2)
	require.NoError(t, err)
	assert.Equal(t, []int64{5}, messageIDs(page.Messages))
	assert.Equal(t, int64(5), page.NextCursorID)
	assert.False(t, page.HasMore)

	page, err = svc.GetConversationMessages(ctx, 1, MessageDirectionForward, 5, 2)
	require.NoError(t, err)
	assert.Empty(t, page.Messages)
	assert.Equal(t, int64(5), page.NextCursorID)
	assert.False(t, page.HasMore)
}

func TestConversationService_GetConversationMessages_Validation(t *testing.T) {
	store := newTimelineStore(5, 5)
	svc := newTestConversationService(t, store, nil)
	ctx := context.Background()

	_, err := svc.GetConversationMessages(ctx, 1, "sideways", 0, 10)
	require.Error(t, err)
	_, err = svc.GetConversationMessages(ctx, 1, MessageDirectionForward, 99, 10)
	require.Error(t, err, "cursor_id must belong to the conversation")
	_, err = svc.GetConversationMessages(ctx, 2, MessageDirectionBackward, 0, 10)
	require.Error(t, err, "unknown conversation must fail")
}
