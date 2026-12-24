package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type GetConversationHistoryLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetConversationHistoryLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetConversationHistoryLogic {
	return &GetConversationHistoryLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetConversationHistoryLogic) GetConversationHistory(req *types.GetConversationHistoryRequest) (resp *types.GetConversationHistoryResponse, err error) {
	return l.svcCtx.OpenAPI.GetConversationHistory(l.ctx, req)
}
