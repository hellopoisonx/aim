package apps

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type CreateDirectConversationLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateDirectConversationLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateDirectConversationLogic {
	return &CreateDirectConversationLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *CreateDirectConversationLogic) CreateDirectConversation(req *types.CreateDirectConversationRequest) (resp *types.CreateDirectConversationResponse, err error) {
	owner, err := requireOwner(l.ctx)
	if err != nil {
		return nil, err
	}
	return l.svcCtx.OpenAPI.CreateDirectConversation(l.ctx, owner, req.Id)
}
