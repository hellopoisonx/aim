package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type UninstallAppLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewUninstallAppLogic(ctx context.Context, svcCtx *svc.ServiceContext) *UninstallAppLogic {
	return &UninstallAppLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *UninstallAppLogic) UninstallApp(req *types.UninstallAppRequest) (resp *types.UninstallAppResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.UninstallApp(l.ctx, owner, req)
}
