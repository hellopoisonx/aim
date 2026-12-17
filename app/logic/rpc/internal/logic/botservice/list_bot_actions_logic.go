package botservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type ListBotActionsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListBotActionsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListBotActionsLogic {
	return &ListBotActionsLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListBotActionsLogic) ListBotActions(in *pb.ListBotActionsReq) (*pb.ListBotActionsResp, error) {
	botSvc, err := requireBotService(l.svcCtx)
	if err != nil {
		return nil, err
	}

	actions, err := botSvc.ListBotActions(l.ctx)
	if err != nil {
		return nil, err
	}

	resp := make([]*pb.BotActionInfo, 0, len(actions))
	for _, a := range actions {
		resp = append(resp, botActionToProto(a))
	}

	return &pb.ListBotActionsResp{Actions: resp}, nil
}
