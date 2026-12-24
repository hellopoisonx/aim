package openapibridgeservicelogic

import (
	"context"

	conversationservicelogic "github.com/hellopoisonx/aim/app/logic/rpc/internal/logic/conversationservice"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type GetExternalConversationMembersLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetExternalConversationMembersLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetExternalConversationMembersLogic {
	return &GetExternalConversationMembersLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetExternalConversationMembersLogic) GetExternalConversationMembers(in *pb.GetExternalConversationMembersReq) (*pb.GetConversationMembersDetailResp, error) {
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true); err != nil {
		return nil, err
	}
	if err := requireConversationMember(l.ctx, l.svcCtx, in.GetConversationId(), in.GetShadowUserId()); err != nil {
		return nil, err
	}
	return conversationservicelogic.NewGetConversationMembersDetailLogic(l.ctx, l.svcCtx).GetConversationMembersDetail(&pb.GetConversationMembersDetailReq{ConversationId: in.GetConversationId()})
}
