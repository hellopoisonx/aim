package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type ListInstallationsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListInstallationsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListInstallationsLogic {
	return &ListInstallationsLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *ListInstallationsLogic) ListInstallations(req *types.ListInstallationsRequest) (resp *types.ListInstallationsResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.ListInstallations(l.ctx, owner, req.Id)
}
