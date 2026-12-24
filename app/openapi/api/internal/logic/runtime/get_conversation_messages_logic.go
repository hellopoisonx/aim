// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type GetConversationMessagesLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetConversationMessagesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetConversationMessagesLogic {
	return &GetConversationMessagesLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetConversationMessagesLogic) GetConversationMessages(req *types.GetConversationMessagesRequest) (resp *types.GetConversationMessagesResponse, err error) {
	return l.svcCtx.OpenAPI.GetConversationMessages(l.ctx, req)
}
