package conversations

import (
	"context"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/conversationservice"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// mockListConversationsService implements conversationservice.ConversationService for testing list conversations.
type mockListConversationsService struct {
	CreateConversationFunc     func(ctx context.Context, in *conversationservice.CreateConversationReq) (*conversationservice.CreateConversationResp, error)
	GetConversationHistoryFunc func(ctx context.Context, in *conversationservice.GetConversationHistoryReq) (*conversationservice.GetConversationHistoryResp, error)
	GetConversationMembersFunc func(ctx context.Context, in *conversationservice.GetConversationMembersReq) (*conversationservice.GetConversationMembersResp, error)
	GetUserConversationsFunc   func(ctx context.Context, in *conversationservice.GetUserConversationsReq) (*conversationservice.GetUserConversationsResp, error)
}

func (m *mockListConversationsService) CreateConversation(ctx context.Context, in *conversationservice.CreateConversationReq, opts ...grpc.CallOption) (*conversationservice.CreateConversationResp, error) {
	if m.CreateConversationFunc != nil {
		return m.CreateConversationFunc(ctx, in)
	}
	return nil, errors.New("CreateConversation not implemented")
}

func (m *mockListConversationsService) GetConversationHistory(ctx context.Context, in *conversationservice.GetConversationHistoryReq, opts ...grpc.CallOption) (*conversationservice.GetConversationHistoryResp, error) {
	if m.GetConversationHistoryFunc != nil {
		return m.GetConversationHistoryFunc(ctx, in)
	}
	return nil, errors.New("GetConversationHistory not implemented")
}

func (m *mockListConversationsService) GetConversationTimeline(ctx context.Context, in *conversationservice.GetConversationTimelineReq, opts ...grpc.CallOption) (*conversationservice.GetConversationTimelineResp, error) {
	return nil, errors.New("GetConversationTimeline not implemented")
}

func (m *mockListConversationsService) GetConversationMembers(ctx context.Context, in *conversationservice.GetConversationMembersReq, opts ...grpc.CallOption) (*conversationservice.GetConversationMembersResp, error) {
	if m.GetConversationMembersFunc != nil {
		return m.GetConversationMembersFunc(ctx, in)
	}
	return nil, errors.New("GetConversationMembers not implemented")
}

func (m *mockListConversationsService) GetUserConversations(ctx context.Context, in *conversationservice.GetUserConversationsReq, opts ...grpc.CallOption) (*conversationservice.GetUserConversationsResp, error) {
	if m.GetUserConversationsFunc != nil {
		return m.GetUserConversationsFunc(ctx, in)
	}
	return nil, errors.New("GetUserConversations not implemented")
}

func (m *mockListConversationsService) GrantGroupAdmin(ctx context.Context, in *conversationservice.GrantGroupAdminReq, opts ...grpc.CallOption) (*conversationservice.GrantGroupAdminResp, error) {
	return nil, errors.New("GrantGroupAdmin not implemented")
}

func (m *mockListConversationsService) RevokeGroupAdmin(ctx context.Context, in *conversationservice.RevokeGroupAdminReq, opts ...grpc.CallOption) (*conversationservice.RevokeGroupAdminResp, error) {
	return nil, errors.New("RevokeGroupAdmin not implemented")
}

func (m *mockListConversationsService) TransferGroupOwner(ctx context.Context, in *conversationservice.TransferGroupOwnerReq, opts ...grpc.CallOption) (*conversationservice.TransferGroupOwnerResp, error) {
	return nil, errors.New("TransferGroupOwner not implemented")
}

func TestListConversations(t *testing.T) {
	is := assert.New(t)

	tests := []struct {
		name      string
		mockSetup func(*mockListConversationsService)
		wantResp  *types.ListConversationsResponse
		wantErr   *errorx.CodeError
	}{
		{
			name:      "unauthorized - no identity in context",
			mockSetup: func(*mockListConversationsService) {},
			wantResp:  nil,
			wantErr:   errorx.NewCodeError(errorx.CodeAuth, "unauthorized"),
		},
		{
			name: "nil client",
			mockSetup: func(ms *mockListConversationsService) {
				*ms = mockListConversationsService{}
			},
			wantResp: nil,
			wantErr:  errorx.NewCodeError(errorx.CodeInternal, "internal error"),
		},
		{
			name: "rpc error - gRPC application error",
			mockSetup: func(ms *mockListConversationsService) {
				ms.GetUserConversationsFunc = func(ctx context.Context, in *conversationservice.GetUserConversationsReq) (*conversationservice.GetUserConversationsResp, error) {
					st := status.New(codes.NotFound, "user not found")
					return nil, st.Err()
				}
			},
			wantResp: nil,
			wantErr:  errorx.NewCodeError(errorx.CodeNotFound, "user not found"),
		},
		{
			name: "rpc error - gRPC infrastructure error",
			mockSetup: func(ms *mockListConversationsService) {
				ms.GetUserConversationsFunc = func(ctx context.Context, in *conversationservice.GetUserConversationsReq) (*conversationservice.GetUserConversationsResp, error) {
					st := status.New(codes.Unavailable, "service unavailable")
					return nil, st.Err()
				}
			},
			wantResp: nil,
			wantErr:  errorx.NewCodeError(errorx.CodeInternal, "internal error"),
		},
		{
			name: "rpc error - non-gRPC error",
			mockSetup: func(ms *mockListConversationsService) {
				ms.GetUserConversationsFunc = func(ctx context.Context, in *conversationservice.GetUserConversationsReq) (*conversationservice.GetUserConversationsResp, error) {
					return nil, errors.New("some unexpected error")
				}
			},
			wantResp: nil,
			wantErr:  errorx.NewCodeError(errorx.CodeInternal, "internal error"),
		},
		{
			name: "success - empty conversations",
			mockSetup: func(ms *mockListConversationsService) {
				ms.GetUserConversationsFunc = func(ctx context.Context, in *conversationservice.GetUserConversationsReq) (*conversationservice.GetUserConversationsResp, error) {
					is.Equal(int64(42), in.UserId)
					return &conversationservice.GetUserConversationsResp{
						Conversations: []*pb.ConversationResponse{},
					}, nil
				}
			},
			wantResp: &types.ListConversationsResponse{
				Conversations: []types.ConversationItem{},
			},
			wantErr: nil,
		},
		{
			name: "success - with conversations",
			mockSetup: func(ms *mockListConversationsService) {
				ms.GetUserConversationsFunc = func(ctx context.Context, in *conversationservice.GetUserConversationsReq) (*conversationservice.GetUserConversationsResp, error) {
					return &conversationservice.GetUserConversationsResp{
						Conversations: []*pb.ConversationResponse{
							{
								Id:               1,
								ConversationType: "direct",
								IsActive:         true,
								CreatedAt:        1700000000,
								MemberIds:        []int64{42, 100},
							},
							{
								Id:               2,
								ConversationType: "group",
								IsActive:         false,
								CreatedAt:        1700000100,
								MemberIds:        []int64{42, 100, 200},
							},
						},
					}, nil
				}
			},
			wantResp: &types.ListConversationsResponse{
				Conversations: []types.ConversationItem{
					{
						ConversationId:   1,
						ConversationType: "direct",
						IsActive:         true,
						CreatedAt:        1700000000,
						MemberIds:        []int64{42, 100},
					},
					{
						ConversationId:   2,
						ConversationType: "group",
						IsActive:         false,
						CreatedAt:        1700000100,
						MemberIds:        []int64{42, 100, 200},
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "success - nil conversations treated as empty",
			mockSetup: func(ms *mockListConversationsService) {
				ms.GetUserConversationsFunc = func(ctx context.Context, in *conversationservice.GetUserConversationsReq) (*conversationservice.GetUserConversationsResp, error) {
					return &conversationservice.GetUserConversationsResp{
						Conversations: nil,
					}, nil
				}
			},
			wantResp: &types.ListConversationsResponse{
				Conversations: []types.ConversationItem{},
			},
			wantErr: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := &mockListConversationsService{}
			tt.mockSetup(mockClient)

			svcCtx := &svc.ServiceContext{
				LogicConversationClient: mockClient,
			}

			var ctx context.Context
			if tt.wantErr != nil && tt.wantErr.Code == errorx.CodeAuth {
				ctx = context.Background()
			} else {
				ctx = authctx.WithIdentity(context.Background(), authctx.Identity{UserID: 42, DeviceID: "test-device"})
			}
			logic := NewListConversationsLogic(ctx, svcCtx)

			resp, err := logic.ListConversations()

			if tt.wantErr != nil {
				require.Error(t, err)
				var codeErr *errorx.CodeError
				require.ErrorAs(t, err, &codeErr)
				require.Equal(t, tt.wantErr.Code, codeErr.Code)
				require.Equal(t, tt.wantErr.Message, codeErr.Message)
				require.Nil(t, resp)
			} else {
				require.NoError(t, err)
				require.Equal(t, tt.wantResp, resp)
			}
		})
	}
}

func (m *mockListConversationsService) AddGroupMembers(ctx context.Context, in *pb.AddGroupMembersReq, opts ...grpc.CallOption) (*pb.AddGroupMembersResp, error) {
	return nil, errors.New("AddGroupMembers not implemented")
}

func (m *mockListConversationsService) RemoveGroupMembers(ctx context.Context, in *pb.RemoveGroupMembersReq, opts ...grpc.CallOption) (*pb.RemoveGroupMembersResp, error) {
	return nil, errors.New("RemoveGroupMembers not implemented")
}

func (m *mockListConversationsService) LeaveGroup(ctx context.Context, in *pb.LeaveGroupReq, opts ...grpc.CallOption) (*pb.LeaveGroupResp, error) {
	return nil, errors.New("LeaveGroup not implemented")
}

func (m *mockListConversationsService) DismissGroup(ctx context.Context, in *pb.DismissGroupReq, opts ...grpc.CallOption) (*pb.DismissGroupResp, error) {
	return nil, errors.New("DismissGroup not implemented")
}

func (m *mockListConversationsService) UpdateGroupInfo(ctx context.Context, in *pb.UpdateGroupInfoReq, opts ...grpc.CallOption) (*pb.UpdateGroupInfoResp, error) {
	return nil, errors.New("UpdateGroupInfo not implemented")
}

func (m *mockListConversationsService) GetConversationMembersDetail(ctx context.Context, in *pb.GetConversationMembersDetailReq, opts ...grpc.CallOption) (*pb.GetConversationMembersDetailResp, error) {
	return nil, errors.New("GetConversationMembersDetail not implemented")
}

func (m *mockListConversationsService) UpdateReadReceipt(ctx context.Context, in *pb.UpdateReadReceiptReq, opts ...grpc.CallOption) (*pb.UpdateReadReceiptResp, error) {
	return nil, errors.New("UpdateReadReceipt not implemented")
}

func (m *mockListConversationsService) ListConversationReadStates(ctx context.Context, in *pb.ListConversationReadStatesReq, opts ...grpc.CallOption) (*pb.ListConversationReadStatesResp, error) {
	return nil, errors.New("ListConversationReadStates not implemented")
}
