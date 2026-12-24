package openapibridgeservicelogic

import (
	"context"

	conversationservicelogic "github.com/hellopoisonx/aim/app/logic/rpc/internal/logic/conversationservice"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type ListExternalConversationsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListExternalConversationsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListExternalConversationsLogic {
	return &ListExternalConversationsLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *ListExternalConversationsLogic) ListExternalConversations(in *pb.ListExternalConversationsReq) (*pb.ListExternalConversationsResp, error) {
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true); err != nil {
		return nil, err
	}
	resp, err := conversationservicelogic.NewGetUserConversationsLogic(l.ctx, l.svcCtx).GetUserConversations(&pb.GetUserConversationsReq{UserId: in.GetShadowUserId()})
	if err != nil {
		return nil, err
	}
	return &pb.ListExternalConversationsResp{Conversations: resp.GetConversations()}, nil
}
