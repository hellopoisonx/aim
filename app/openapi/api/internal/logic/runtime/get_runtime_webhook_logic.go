package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type GetRuntimeWebhookLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetRuntimeWebhookLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetRuntimeWebhookLogic {
	return &GetRuntimeWebhookLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetRuntimeWebhookLogic) GetRuntimeWebhook() (resp *types.GetWebhookResponse, err error) {
	return l.svcCtx.OpenAPI.GetRuntimeWebhook(l.ctx)
}
