package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type CreateCredentialLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateCredentialLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateCredentialLogic {
	return &CreateCredentialLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *CreateCredentialLogic) CreateCredential(req *types.CreateCredentialRequest) (resp *types.CreateCredentialResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.CreateCredential(l.ctx, owner, req)
}
