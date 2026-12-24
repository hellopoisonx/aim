package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type RotateCredentialLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRotateCredentialLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RotateCredentialLogic {
	return &RotateCredentialLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *RotateCredentialLogic) RotateCredential(req *types.CredentialActionRequest) (resp *types.RotateCredentialResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.RotateCredential(l.ctx, owner, req)
}
