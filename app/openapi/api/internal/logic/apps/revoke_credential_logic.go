package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type RevokeCredentialLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRevokeCredentialLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RevokeCredentialLogic {
	return &RevokeCredentialLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *RevokeCredentialLogic) RevokeCredential(req *types.CredentialActionRequest) (resp *types.RevokeCredentialResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.RevokeCredential(l.ctx, owner, req)
}
