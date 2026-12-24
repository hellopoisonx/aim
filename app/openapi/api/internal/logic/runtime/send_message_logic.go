package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type SendMessageLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSendMessageLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SendMessageLogic {
	return &SendMessageLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *SendMessageLogic) SendMessage(req *types.SendMessageRequest) (resp *types.SendMessageResponse, err error) {
	return l.svcCtx.OpenAPI.SendMessage(l.ctx, req)
}
