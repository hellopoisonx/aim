package botservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type ListUserBotsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListUserBotsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListUserBotsLogic {
	return &ListUserBotsLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListUserBotsLogic) ListUserBots(in *pb.ListUserBotsReq) (*pb.ListUserBotsResp, error) {
	botSvc, err := requireBotService(l.svcCtx)
	if err != nil {
		return nil, err
	}

	bots, err := botSvc.ListUserBots(l.ctx, in.GetOwnerUserId())
	if err != nil {
		return nil, err
	}

	respBots := make([]*pb.UserBotInfo, 0, len(bots))
	for _, b := range bots {
		respBots = append(respBots, userBotToProto(b))
	}

	return &pb.ListUserBotsResp{Bots: respBots}, nil
}
