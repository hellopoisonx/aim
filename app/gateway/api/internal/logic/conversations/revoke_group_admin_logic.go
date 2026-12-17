// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package conversations

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/conversationservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type RevokeGroupAdminLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRevokeGroupAdminLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RevokeGroupAdminLogic {
	return &RevokeGroupAdminLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *RevokeGroupAdminLogic) RevokeGroupAdmin(req *types.RevokeGroupAdminRequest) (resp *types.MutationResult, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	_, err = l.svcCtx.LogicConversationClient.RevokeGroupAdmin(l.ctx, &conversationservice.RevokeGroupAdminReq{
		ConversationId: req.Id,
		OperatorId:     userID,
		TargetUserId:   req.UserId,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "revoke group admin", err)
	}
	return &types.MutationResult{Success: true}, nil
}
