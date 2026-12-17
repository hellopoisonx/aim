package userbots

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/pbconv"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/botservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type GetUserBotLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetUserBotLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetUserBotLogic {
	return &GetUserBotLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetUserBotLogic) GetUserBot(req *types.GetUserBotRequest) (resp *types.GetUserBotResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	rpcResp, err := l.svcCtx.LogicBotClient.GetUserBot(l.ctx, &botservice.GetUserBotReq{
		OwnerUserId: userID, BotUserId: req.Id,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "get user bot", err)
	}
	return &types.GetUserBotResponse{Bot: pbconv.UserBot(rpcResp.GetBot())}, nil
}
