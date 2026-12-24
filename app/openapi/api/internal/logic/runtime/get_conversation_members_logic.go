package runtime

import (
	"context"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
)

type GetConversationMembersLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetConversationMembersLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetConversationMembersLogic {
	return &GetConversationMembersLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetConversationMembersLogic) GetConversationMembers(req *types.GetConversationMembersRequest) (resp *types.GetConversationMembersResponse, err error) {
	return l.svcCtx.OpenAPI.GetConversationMembers(l.ctx, req.Id)
}
