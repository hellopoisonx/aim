package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type GetMeLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetMeLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetMeLogic {
	return &GetMeLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetMeLogic) GetMe() (resp *types.OpenAPIMeResponse, err error) {
	return l.svcCtx.OpenAPI.GetMe(l.ctx)
}
