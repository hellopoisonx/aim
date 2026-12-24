package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type SetManagementWebhookLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetManagementWebhookLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetManagementWebhookLogic {
	return &SetManagementWebhookLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *SetManagementWebhookLogic) SetManagementWebhook(req *types.SetAppWebhookRequest) (resp *types.SetWebhookResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.SetManagementWebhook(l.ctx, owner, req)
}
