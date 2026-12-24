package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type DeleteManagementWebhookLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDeleteManagementWebhookLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DeleteManagementWebhookLogic {
	return &DeleteManagementWebhookLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *DeleteManagementWebhookLogic) DeleteManagementWebhook(req *types.GetAppRequest) (resp *types.DeleteWebhookResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.DeleteManagementWebhook(l.ctx, owner, req.Id)
}
