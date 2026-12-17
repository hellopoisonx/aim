package botservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type SetUserBotStatusLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetUserBotStatusLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetUserBotStatusLogic {
	return &SetUserBotStatusLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *SetUserBotStatusLogic) SetUserBotStatus(in *pb.SetUserBotStatusReq) (*pb.SetUserBotStatusResp, error) {
	botSvc, err := requireBot(l.svcCtx, in.GetBotUserId())
	if err != nil {
		return nil, err
	}

	bot, err := botSvc.SetUserBotStatus(l.ctx,
		in.GetOwnerUserId(), in.GetBotUserId(), in.GetEnabled())
	if err != nil {
		return nil, err
	}

	return &pb.SetUserBotStatusResp{Bot: userBotToProto(bot)}, nil
}
