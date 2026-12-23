package push

import (
	"context"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/cache"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	gwpb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"
)

// SystemSenderInfo is the sender block of a system-originated push.
func SystemSenderInfo() *gwpb.SenderInfo {
	return &gwpb.SenderInfo{
		Name:  sharedconversation.SystemSenderName,
		Email: sharedconversation.SystemSenderEmail,
	}
}

// SenderInfoForUser resolves the sender block for userID, falling back to an
// empty block when no user client is configured.
func SenderInfoForUser(ctx context.Context, svcCtx *svc.ServiceContext, userID int64) (*gwpb.SenderInfo, error) {
	if userID == 0 {
		return SystemSenderInfo(), nil
	}

	if svcCtx.LogicUserClient == nil {
		return &gwpb.SenderInfo{}, nil
	}

	fetch := func() (cache.SenderInfo, error) {
		resp, err := svcCtx.LogicUserClient.GetUserInfo(ctx, &logicpb.GetUserInfoReq{Id: userID})
		if err != nil {
			return cache.SenderInfo{}, err
		}
		user := resp.GetUser()
		return cache.SenderInfo{
			Name:  user.GetNickname(),
			Email: user.GetEmail(),
		}, nil
	}

	if svcCtx.SenderInfoCache == nil {
		info, err := fetch()
		if err != nil {
			return nil, err
		}
		return &gwpb.SenderInfo{Name: info.Name, Email: info.Email}, nil
	}

	info, err := svcCtx.SenderInfoCache.Take(ctx, sharedcache.SenderInfoKey(userID), fetch)
	if err != nil {
		return nil, err
	}

	return &gwpb.SenderInfo{Name: info.Name, Email: info.Email}, nil
}
