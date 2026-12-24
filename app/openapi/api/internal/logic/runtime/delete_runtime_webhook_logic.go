package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type DeleteRuntimeWebhookLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDeleteRuntimeWebhookLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DeleteRuntimeWebhookLogic {
	return &DeleteRuntimeWebhookLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *DeleteRuntimeWebhookLogic) DeleteRuntimeWebhook() (resp *types.DeleteWebhookResponse, err error) {
	return l.svcCtx.OpenAPI.DeleteRuntimeWebhook(l.ctx)
}
