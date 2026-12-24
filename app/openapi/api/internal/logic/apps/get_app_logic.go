package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type GetAppLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetAppLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetAppLogic {
	return &GetAppLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetAppLogic) GetApp(req *types.GetAppRequest) (resp *types.GetAppResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.GetApp(l.ctx, owner, req.Id)
}
