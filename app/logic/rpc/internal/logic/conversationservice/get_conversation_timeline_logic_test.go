package conversationservicelogic

import (
	"context"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/servicefakes"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetConversationTimelineLogic(t *testing.T) {
	store := servicefakes.NewConversationStore()
	convID := generateTestConversationID()
	store.Conversations[convID] = orm.Conversation{
		ID:               convID,
		ConversationType: "group",
		IsActive:         true,
		LastSeq:          3,
		CreatedAt:        newTS(),
	}
	now := time.Now()
	store.Messages[convID] = []orm.Message{
		{ID: 11, ConversationID: convID, SenderID: 1, MessageType: "text", Seq: 1, Content: []byte(`"hello"`), Mentions: []byte(`["2"]`), CreatedAt: now},
		{ID: 12, ConversationID: convID, SenderID: 0, MessageType: "system", Seq: 2, Content: []byte(`{"event":"group_renamed"}`), CreatedAt: now.Add(time.Second)},
		{ID: 13, ConversationID: convID, SenderID: 2, MessageType: "text", Seq: 3, Content: []byte(`"world"`), CreatedAt: now.Add(2 * time.Second)},
	}

	svcCtx := &svc.ServiceContext{
		ConversationService: newTestConversationService(store),
		UserInfoService: &fakeUserInfoService{users: map[int64]orm.UserInfo{
			1: {ID: 1, Email: "user1@example.com", Nickname: "User 1"},
			2: {ID: 2, Email: "user2@example.com", Nickname: "User 2"},
		}},
	}

	l := NewGetConversationTimelineLogic(context.Background(), svcCtx)
	resp, err := l.GetConversationTimeline(&pb.GetConversationTimelineReq{ConversationId: convID, AfterCursor: 0, Limit: 2})
	require.NoError(t, err)

	require.Len(t, resp.GetMessages(), 2)
	first := resp.GetMessages()[0]
	assert.Equal(t, int64(11), first.GetId())
	assert.Equal(t, int64(1), first.GetSeq())
	assert.Equal(t, "hello", first.GetContent())
	assert.Equal(t, "User 1", first.GetSenderInfo().GetName())
	assert.Equal(t, "user1@example.com", first.GetSenderInfo().GetEmail())
	assert.Equal(t, []string{"2"}, first.GetMentions())
	assert.Empty(t, first.GetReadDetails(), "the timeline leaves read_details empty")

	system := resp.GetMessages()[1]
	assert.Equal(t, int64(2), system.GetSeq())
	assert.True(t, system.GetIsSystem())
	assert.Equal(t, `{"event":"group_renamed"}`, system.GetContent())

	assert.Equal(t, int64(2), resp.GetNextCursor())
	assert.Equal(t, int64(3), resp.GetLatestCursor())
	assert.True(t, resp.GetHasMore())

	resp, err = l.GetConversationTimeline(&pb.GetConversationTimelineReq{ConversationId: convID, AfterCursor: 2})
	require.NoError(t, err)
	require.Len(t, resp.GetMessages(), 1)
	assert.Equal(t, int64(13), resp.GetMessages()[0].GetId())
	assert.Equal(t, int64(3), resp.GetNextCursor())
	assert.False(t, resp.GetHasMore())
}

func TestGetConversationTimelineLogic_NilService(t *testing.T) {
	l := NewGetConversationTimelineLogic(context.Background(), &svc.ServiceContext{})

	_, err := l.GetConversationTimeline(&pb.GetConversationTimelineReq{ConversationId: 1})
	require.Error(t, err)
}

func TestGetConversationTimelineLogic_Validation(t *testing.T) {
	l := NewGetConversationTimelineLogic(context.Background(), &svc.ServiceContext{ConversationService: newTestConversationService(servicefakes.NewConversationStore())})

	_, err := l.GetConversationTimeline(&pb.GetConversationTimelineReq{ConversationId: 0})
	require.Error(t, err)
}
