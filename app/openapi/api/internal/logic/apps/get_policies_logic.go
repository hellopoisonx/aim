package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type GetPoliciesLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetPoliciesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetPoliciesLogic {
	return &GetPoliciesLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetPoliciesLogic) GetPolicies(req *types.GetPoliciesRequest) (resp *types.GetPoliciesResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.GetPolicies(l.ctx, owner, req.Id)
}
