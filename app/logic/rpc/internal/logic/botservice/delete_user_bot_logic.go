package botservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type DeleteUserBotLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDeleteUserBotLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DeleteUserBotLogic {
	return &DeleteUserBotLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *DeleteUserBotLogic) DeleteUserBot(in *pb.DeleteUserBotReq) (*pb.DeleteUserBotResp, error) {
	botSvc, err := requireBot(l.svcCtx, in.GetBotUserId())
	if err != nil {
		return nil, err
	}

	deleted, err := botSvc.DeleteUserBot(l.ctx,
		in.GetOwnerUserId(), in.GetBotUserId())
	if err != nil {
		return nil, err
	}

	return &pb.DeleteUserBotResp{Deleted: deleted}, nil
}
