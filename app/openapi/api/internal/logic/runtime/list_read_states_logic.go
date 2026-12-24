package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type ListReadStatesLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListReadStatesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListReadStatesLogic {
	return &ListReadStatesLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *ListReadStatesLogic) ListReadStates(req *types.ListReadStatesRequest) (resp *types.ListReadStatesResponse, err error) {
	return l.svcCtx.OpenAPI.ListReadStates(l.ctx, req.Id)
}
