package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type GetManagementWebhookLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetManagementWebhookLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetManagementWebhookLogic {
	return &GetManagementWebhookLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetManagementWebhookLogic) GetManagementWebhook(req *types.GetAppRequest) (resp *types.GetWebhookResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.GetManagementWebhook(l.ctx, owner, req.Id)
}
