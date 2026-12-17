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

type RenameFriendTagLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRenameFriendTagLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RenameFriendTagLogic {
	return &RenameFriendTagLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *RenameFriendTagLogic) RenameFriendTag(req *types.RenameFriendTagRequest) (resp *types.RenameFriendTagResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}

	rpcResp, err := l.svcCtx.LogicFriendshipClient.RenameFriendTag(l.ctx, &friendshipservice.RenameFriendTagReq{
		UserId: userID,
		TagId:  req.Id,
		Name:   req.Name,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "rename friend tag", err)
	}

	return &types.RenameFriendTagResponse{
		Tag: pbconv.FriendTag(rpcResp.GetTag()),
	}, nil
}
