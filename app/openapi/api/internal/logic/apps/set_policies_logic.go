package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type SetPoliciesLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetPoliciesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetPoliciesLogic {
	return &SetPoliciesLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *SetPoliciesLogic) SetPolicies(req *types.SetPoliciesRequest) (resp *types.SetPoliciesResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.SetPolicies(l.ctx, owner, req)
}
