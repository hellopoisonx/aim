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

type UpdateUserBotProfileLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewUpdateUserBotProfileLogic(ctx context.Context, svcCtx *svc.ServiceContext) *UpdateUserBotProfileLogic {
	return &UpdateUserBotProfileLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *UpdateUserBotProfileLogic) UpdateUserBotProfile(req *types.UpdateUserBotProfileRequest) (resp *types.UpdateUserBotProfileResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	rpcResp, err := l.svcCtx.LogicBotClient.UpdateUserBotProfile(l.ctx, &botservice.UpdateUserBotProfileReq{
		OwnerUserId: userID, BotUserId: req.Id, Nickname: req.Nickname, Avatar: req.Avatar,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "update user bot profile", err)
	}
	return &types.UpdateUserBotProfileResponse{Bot: pbconv.UserBot(rpcResp.GetBot())}, nil
}
