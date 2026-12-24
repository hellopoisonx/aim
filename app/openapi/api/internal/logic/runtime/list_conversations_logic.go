package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type ListConversationsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListConversationsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListConversationsLogic {
	return &ListConversationsLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *ListConversationsLogic) ListConversations() (resp *types.ListConversationsResponse, err error) {
	return l.svcCtx.OpenAPI.ListConversations(l.ctx)
}
