package conversations

import (
	"context"
	"testing"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/conversationservice"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func timelineTestContext(userID int64) context.Context {
	return authctx.WithIdentity(context.Background(), authctx.Identity{UserID: userID, DeviceID: "test-device"})
}

func TestGetConversationTimelineLogic_MapsResponse(t *testing.T) {
	var gotReq *conversationservice.GetConversationTimelineReq
	mockClient := &mockGetHistoryConversationService{
		GetConversationMembersFunc: func(context.Context, *conversationservice.GetConversationMembersReq) (*conversationservice.GetConversationMembersResp, error) {
			return &conversationservice.GetConversationMembersResp{MemberIds: []int64{42, 7}}, nil
		},
		GetConversationTimelineFunc: func(_ context.Context, in *conversationservice.GetConversationTimelineReq) (*conversationservice.GetConversationTimelineResp, error) {
			gotReq = in
			return &conversationservice.GetConversationTimelineResp{
				Messages: []*pb.MessageItem{
					{Id: 11, ConversationId: 9, SenderId: 7, MessageType: "text", Content: "hello", Seq: 4, CreatedAt: 1700000000000},
				},
				NextCursor:   4,
				LatestCursor: 6,
				HasMore:      true,
			}, nil
		},
	}

	logic := NewGetConversationTimelineLogic(timelineTestContext(42), &svc.ServiceContext{LogicConversationClient: mockClient})

	resp, err := logic.GetConversationTimeline(&types.GetConversationTimelineRequest{Id: 9, AfterCursor: 3, Limit: 20})
	require.NoError(t, err)
	require.NotNil(t, gotReq)
	assert.Equal(t, int64(9), gotReq.GetConversationId())
	assert.Equal(t, int64(3), gotReq.GetAfterCursor())
	assert.Equal(t, int32(20), gotReq.GetLimit())

	require.Len(t, resp.Messages, 1)
	assert.Equal(t, int64(11), resp.Messages[0].Id)
	assert.Equal(t, int64(4), resp.Messages[0].Seq)
	assert.Empty(t, resp.Messages[0].ReadDetails, "the timeline leaves read_details empty")
	assert.Equal(t, int64(4), resp.NextCursor)
	assert.Equal(t, int64(6), resp.LatestCursor)
	assert.True(t, resp.HasMore)
}

func TestGetConversationTimelineLogic_RequiresIdentity(t *testing.T) {
	logic := NewGetConversationTimelineLogic(context.Background(), &svc.ServiceContext{})

	_, err := logic.GetConversationTimeline(&types.GetConversationTimelineRequest{Id: 9})
	require.Error(t, err)
	var codeErr *errorx.CodeError
	require.ErrorAs(t, err, &codeErr)
	assert.Equal(t, errorx.CodeAuth, codeErr.Code)
}

func TestGetConversationTimelineLogic_RejectsNonMembers(t *testing.T) {
	mockClient := &mockGetHistoryConversationService{
		GetConversationMembersFunc: func(context.Context, *conversationservice.GetConversationMembersReq) (*conversationservice.GetConversationMembersResp, error) {
			return &conversationservice.GetConversationMembersResp{MemberIds: []int64{7}}, nil
		},
		GetConversationTimelineFunc: func(context.Context, *conversationservice.GetConversationTimelineReq) (*conversationservice.GetConversationTimelineResp, error) {
			t.Fatal("the timeline lookup must not run for a non-member")
			return nil, nil
		},
	}

	logic := NewGetConversationTimelineLogic(timelineTestContext(42), &svc.ServiceContext{LogicConversationClient: mockClient})

	_, err := logic.GetConversationTimeline(&types.GetConversationTimelineRequest{Id: 9})
	require.Error(t, err)
	var codeErr *errorx.CodeError
	require.ErrorAs(t, err, &codeErr)
	assert.Equal(t, errorx.CodeForbidden, codeErr.Code)
}

func TestGetConversationTimelineLogic_ValidatesCursor(t *testing.T) {
	mockClient := &mockGetHistoryConversationService{
		GetConversationMembersFunc: func(context.Context, *conversationservice.GetConversationMembersReq) (*conversationservice.GetConversationMembersResp, error) {
			return &conversationservice.GetConversationMembersResp{MemberIds: []int64{42}}, nil
		},
	}

	logic := NewGetConversationTimelineLogic(timelineTestContext(42), &svc.ServiceContext{LogicConversationClient: mockClient})

	_, err := logic.GetConversationTimeline(&types.GetConversationTimelineRequest{Id: 0})
	require.Error(t, err)
	var codeErr *errorx.CodeError
	require.ErrorAs(t, err, &codeErr)
	assert.Equal(t, errorx.CodeBadInput, codeErr.Code)

	_, err = logic.GetConversationTimeline(&types.GetConversationTimelineRequest{Id: 9, AfterCursor: -1})
	require.Error(t, err)
	require.ErrorAs(t, err, &codeErr)
	assert.Equal(t, errorx.CodeBadInput, codeErr.Code)
}
