package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type MarkReadLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewMarkReadLogic(ctx context.Context, svcCtx *svc.ServiceContext) *MarkReadLogic {
	return &MarkReadLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *MarkReadLogic) MarkRead(req *types.MarkReadRequest) (resp *types.MarkReadResponse, err error) {
	return l.svcCtx.OpenAPI.MarkRead(l.ctx, req)
}
