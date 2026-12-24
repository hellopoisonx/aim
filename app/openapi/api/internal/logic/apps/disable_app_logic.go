package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type DisableAppLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDisableAppLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DisableAppLogic {
	return &DisableAppLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *DisableAppLogic) DisableApp(req *types.AppActionRequest) (resp *types.AppActionResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.SetAppEnabled(l.ctx, owner, req.Id, false)
}
