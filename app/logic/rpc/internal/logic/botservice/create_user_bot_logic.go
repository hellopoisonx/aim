package botservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type CreateUserBotLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateUserBotLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateUserBotLogic {
	return &CreateUserBotLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *CreateUserBotLogic) CreateUserBot(in *pb.CreateUserBotReq) (*pb.CreateUserBotResp, error) {
	botSvc, err := requireBot(l.svcCtx, in.GetBotUserId())
	if err != nil {
		return nil, err
	}

	bot, err := botSvc.CreateUserBot(l.ctx,
		in.GetOwnerUserId(), in.GetBotUserId(),
		in.GetEmail(), in.GetNickname(), in.GetAvatar())
	if err != nil {
		return nil, err
	}

	return &pb.CreateUserBotResp{Bot: userBotToProto(bot)}, nil
}
