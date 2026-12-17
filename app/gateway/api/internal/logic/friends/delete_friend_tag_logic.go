package friends

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/friendshipservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type DeleteFriendTagLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDeleteFriendTagLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DeleteFriendTagLogic {
	return &DeleteFriendTagLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *DeleteFriendTagLogic) DeleteFriendTag(req *types.DeleteFriendTagRequest) (resp *types.DeleteFriendTagResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}

	rpcResp, err := l.svcCtx.LogicFriendshipClient.DeleteFriendTag(l.ctx, &friendshipservice.DeleteFriendTagReq{
		UserId: userID,
		TagId:  req.Id,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "delete friend tag", err)
	}

	return &types.DeleteFriendTagResponse{Deleted: rpcResp.GetDeleted()}, nil
}
