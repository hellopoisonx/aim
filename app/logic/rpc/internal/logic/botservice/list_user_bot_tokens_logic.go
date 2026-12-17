package botservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type ListUserBotTokensLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListUserBotTokensLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListUserBotTokensLogic {
	return &ListUserBotTokensLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListUserBotTokensLogic) ListUserBotTokens(in *pb.ListUserBotTokensReq) (*pb.ListUserBotTokensResp, error) {
	botSvc, err := requireBot(l.svcCtx, in.GetBotUserId())
	if err != nil {
		return nil, err
	}

	tokens, err := botSvc.ListUserBotTokens(l.ctx,
		in.GetOwnerUserId(), in.GetBotUserId())
	if err != nil {
		return nil, err
	}

	resp := make([]*pb.UserBotTokenInfo, 0, len(tokens))
	for _, t := range tokens {
		resp = append(resp, userBotTokenToProto(t))
	}

	return &pb.ListUserBotTokensResp{Tokens: resp}, nil
}
