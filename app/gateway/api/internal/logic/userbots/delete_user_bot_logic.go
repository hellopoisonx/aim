package userbots

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/botservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type DeleteUserBotLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDeleteUserBotLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DeleteUserBotLogic {
	return &DeleteUserBotLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *DeleteUserBotLogic) DeleteUserBot(req *types.DeleteUserBotRequest) (resp *types.DeleteUserBotResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	rpcResp, err := l.svcCtx.LogicBotClient.DeleteUserBot(l.ctx, &botservice.DeleteUserBotReq{
		OwnerUserId: userID, BotUserId: req.Id,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "delete user bot", err)
	}
	return &types.DeleteUserBotResponse{Deleted: rpcResp.GetDeleted()}, nil
}
