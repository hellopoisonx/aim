// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package users

import (
	"context"
	"fmt"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/pbconv"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/peerprofile"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/friendshipservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/events"

	"github.com/zeromicro/go-zero/core/logc"
)

// friendshipStatusPending is the status of a friend request awaiting acceptance.
const friendshipStatusPending = "pending"

type AddFriendLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewAddFriendLogic(ctx context.Context, svcCtx *svc.ServiceContext) *AddFriendLogic {
	return &AddFriendLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *AddFriendLogic) AddFriend(req *types.AddFriendRequest) (resp *types.AddFriendResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}

	if req.Id <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "id is required")
	}

	rpcResp, err := l.svcCtx.LogicFriendshipClient.AddFriend(l.ctx, &friendshipservice.AddFriendReq{
		UserId:   userID,
		FriendId: req.Id,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "add friend", err)
	}

	friendship := rpcResp.GetFriendship()
	if friendship == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}

	item := pbconv.Friendship(friendship)

	// Enrich peer name snapshot via user service.
	peerID := item.FriendId
	if peerID <= 0 {
		peerID = item.UserId
	}
	peerprofile.Enrich(l.ctx, l.svcCtx, peerID, &item)

	if item.Status == friendshipStatusPending {
		// Notify the recipient on every gateway node holding their connections.
		// Best-effort: the application row is already persisted, so a broker
		// hiccup must not fail the REST call.
		if l.svcCtx.FriendAppPub != nil {
			if err := l.svcCtx.FriendAppPub.PublishFriendApplication(l.ctx, events.FriendApplicationEvent{
				TargetUserID:    item.FriendId,
				UserID:          item.UserId,
				FriendID:        item.FriendId,
				Status:          item.Status,
				CreatedAt:       item.CreatedAt,
				UpdatedAt:       item.UpdatedAt,
				RequesterUserID: userID,
				RecipientUserID: item.FriendId,
				ActorID:         userID,
			}); err != nil {
				logc.Alert(l.ctx, fmt.Sprintf("publish friend application failed: %v", err))
			}
		}
	}

	return &types.AddFriendResponse{Friendship: item}, nil
}
