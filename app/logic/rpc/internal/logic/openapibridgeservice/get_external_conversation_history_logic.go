package openapibridgeservicelogic

import (
	"context"

	conversationservicelogic "github.com/hellopoisonx/aim/app/logic/rpc/internal/logic/conversationservice"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type GetExternalConversationHistoryLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetExternalConversationHistoryLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetExternalConversationHistoryLogic {
	return &GetExternalConversationHistoryLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetExternalConversationHistoryLogic) GetExternalConversationHistory(in *pb.GetExternalConversationHistoryReq) (*pb.GetConversationHistoryResp, error) {
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true); err != nil {
		return nil, err
	}
	if err := requireConversationMember(l.ctx, l.svcCtx, in.GetConversationId(), in.GetShadowUserId()); err != nil {
		return nil, err
	}
	return conversationservicelogic.NewGetConversationHistoryLogic(l.ctx, l.svcCtx).GetConversationHistory(&pb.GetConversationHistoryReq{
		ConversationId: in.GetConversationId(), CursorCreatedAt: in.GetCursorCreatedAt(),
		CursorId: in.GetCursorId(), Limit: in.GetLimit(),
	})
}
