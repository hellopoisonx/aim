package userbots

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/botservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type RevokeUserBotTokenLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRevokeUserBotTokenLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RevokeUserBotTokenLogic {
	return &RevokeUserBotTokenLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *RevokeUserBotTokenLogic) RevokeUserBotToken(req *types.RevokeUserBotTokenRequest) (resp *types.RevokeUserBotTokenResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	rpcResp, err := l.svcCtx.LogicBotClient.RevokeUserBotToken(l.ctx, &botservice.RevokeUserBotTokenReq{
		OwnerUserId: userID, BotUserId: req.Id, TokenId: req.TokenId,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "revoke user bot token", err)
	}
	return &types.RevokeUserBotTokenResponse{Revoked: rpcResp.GetRevoked()}, nil
}
