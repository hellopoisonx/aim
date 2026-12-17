package friends

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/pbconv"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/friendshipservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type CreateFriendTagLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateFriendTagLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateFriendTagLogic {
	return &CreateFriendTagLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *CreateFriendTagLogic) CreateFriendTag(req *types.CreateFriendTagRequest) (resp *types.CreateFriendTagResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}

	rpcResp, err := l.svcCtx.LogicFriendshipClient.CreateFriendTag(l.ctx, &friendshipservice.CreateFriendTagReq{
		UserId: userID,
		Name:   req.Name,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "create friend tag", err)
	}

	return &types.CreateFriendTagResponse{
		Tag: pbconv.FriendTag(rpcResp.GetTag()),
	}, nil
}
