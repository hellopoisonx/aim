package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type SetRuntimeWebhookLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetRuntimeWebhookLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetRuntimeWebhookLogic {
	return &SetRuntimeWebhookLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *SetRuntimeWebhookLogic) SetRuntimeWebhook(req *types.SetWebhookRequest) (resp *types.SetWebhookResponse, err error) {
	return l.svcCtx.OpenAPI.SetRuntimeWebhook(l.ctx, req)
}
