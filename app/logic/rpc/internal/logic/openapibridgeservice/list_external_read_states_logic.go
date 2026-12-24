package openapibridgeservicelogic

import (
	"context"

	conversationservicelogic "github.com/hellopoisonx/aim/app/logic/rpc/internal/logic/conversationservice"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type ListExternalReadStatesLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListExternalReadStatesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListExternalReadStatesLogic {
	return &ListExternalReadStatesLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *ListExternalReadStatesLogic) ListExternalReadStates(in *pb.ListExternalReadStatesReq) (*pb.ListConversationReadStatesResp, error) {
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true); err != nil {
		return nil, err
	}
	if err := requireConversationMember(l.ctx, l.svcCtx, in.GetConversationId(), in.GetShadowUserId()); err != nil {
		return nil, err
	}
	return conversationservicelogic.NewListConversationReadStatesLogic(l.ctx, l.svcCtx).ListConversationReadStates(&pb.ListConversationReadStatesReq{ConversationId: in.GetConversationId()})
}
