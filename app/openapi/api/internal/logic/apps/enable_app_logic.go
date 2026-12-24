package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type EnableAppLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewEnableAppLogic(ctx context.Context, svcCtx *svc.ServiceContext) *EnableAppLogic {
	return &EnableAppLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *EnableAppLogic) EnableApp(req *types.AppActionRequest) (resp *types.AppActionResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.SetAppEnabled(l.ctx, owner, req.Id, true)
}
