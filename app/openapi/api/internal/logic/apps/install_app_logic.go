package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type InstallAppLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewInstallAppLogic(ctx context.Context, svcCtx *svc.ServiceContext) *InstallAppLogic {
	return &InstallAppLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *InstallAppLogic) InstallApp(req *types.InstallAppRequest) (resp *types.InstallAppResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.InstallApp(l.ctx, owner, req)
}
