package userbots

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/pbconv"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
)

type EnableUserBotLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewEnableUserBotLogic(ctx context.Context, svcCtx *svc.ServiceContext) *EnableUserBotLogic {
	return &EnableUserBotLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *EnableUserBotLogic) EnableUserBot(req *types.EnableUserBotRequest) (resp *types.EnableUserBotResponse, err error) {
	bot, err := setUserBotStatus(l.ctx, l.svcCtx, "enable user bot", req.Id, true)
	if err != nil {
		return nil, err
	}

	return &types.EnableUserBotResponse{Bot: pbconv.UserBot(bot)}, nil
}
