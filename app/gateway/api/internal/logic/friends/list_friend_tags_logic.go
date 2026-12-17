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

type ListFriendTagsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListFriendTagsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListFriendTagsLogic {
	return &ListFriendTagsLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListFriendTagsLogic) ListFriendTags() (resp *types.ListFriendTagsResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}

	rpcResp, err := l.svcCtx.LogicFriendshipClient.ListFriendTags(l.ctx, &friendshipservice.ListFriendTagsReq{
		UserId: userID,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "list friend tags", err)
	}

	tags := make([]types.FriendTagItem, 0, len(rpcResp.GetTags()))
	for _, t := range rpcResp.GetTags() {
		tags = append(tags, pbconv.FriendTag(t))
	}

	return &types.ListFriendTagsResponse{Tags: tags}, nil
}
