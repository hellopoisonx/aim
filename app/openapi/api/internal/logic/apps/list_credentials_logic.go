package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type ListCredentialsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListCredentialsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListCredentialsLogic {
	return &ListCredentialsLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *ListCredentialsLogic) ListCredentials(req *types.ListCredentialsRequest) (resp *types.ListCredentialsResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.ListCredentials(l.ctx, owner, req.Id)
}
