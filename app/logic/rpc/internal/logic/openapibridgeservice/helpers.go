package openapibridgeservicelogic

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"
)

const defaultExternalAvatar = "https://implement.me"

func requireExternalShadow(ctx context.Context, svcCtx *svc.ServiceContext, shadowUserID int64, requireActive bool) (orm.UserInfo, error) {
	if shadowUserID <= 0 {
		return orm.UserInfo{}, errorx.NewCodeError(errorx.CodeBadInput, "shadow_user_id is required")
	}
	if svcCtx == nil || svcCtx.UserInfoService == nil {
		return orm.UserInfo{}, errorx.NewCodeError(errorx.CodeInternal, "user service is not configured")
	}
	info, err := svcCtx.UserInfoService.GetUserInfo(ctx, shadowUserID)
	if err != nil {
		if errors.Is(err, service.ErrUserNotFound) || errors.Is(err, dao.ErrNotFound) {
			return orm.UserInfo{}, errorx.NewCodeError(errorx.CodeNotFound, "external shadow identity not found")
		}
		return orm.UserInfo{}, err
	}
	if info.UserType != shareduser.TypeExternal {
		return orm.UserInfo{}, errorx.NewCodeError(errorx.CodeForbidden, "identity is not an external application")
	}
	if requireActive && info.Status != shareduser.StatusEnabled {
		return orm.UserInfo{}, errorx.NewCodeError(errorx.CodeOpenAPIAppDisabled, "external application is disabled")
	}
	return info, nil
}

func requireConversationMember(ctx context.Context, svcCtx *svc.ServiceContext, conversationID, shadowUserID int64) error {
	if conversationID <= 0 {
		return errorx.NewCodeError(errorx.CodeBadInput, "conversation_id is required")
	}
	if svcCtx == nil || svcCtx.ConversationService == nil {
		return errorx.NewCodeError(errorx.CodeInternal, "conversation service is not configured")
	}
	membership, ok := svcCtx.ConversationService.(interface {
		IsMember(context.Context, int64, int64) (bool, error)
	})
	if !ok {
		return errorx.NewCodeError(errorx.CodeInternal, "conversation membership check is not available")
	}
	member, err := membership.IsMember(ctx, conversationID, shadowUserID)
	if err != nil {
		return err
	}
	if !member {
		return service.ErrNotMember
	}
	return nil
}

func shadowResp(info orm.UserInfo) *pb.ShadowIdentityResp {
	return &pb.ShadowIdentityResp{
		ShadowUserId: info.ID,
		Nickname:     info.Nickname,
		Avatar:       info.Avatar,
		Status:       int32(info.Status),
		CreatedAt:    info.CreatedAt.UnixMilli(),
		UpdatedAt:    info.UpdatedAt.UnixMilli(),
	}
}

func normalizeNickname(id int64, nickname string) string {
	nickname = strings.TrimSpace(nickname)
	if nickname == "" {
		return "app-" + int64String(id)
	}
	return nickname
}

func normalizeAvatar(avatar string) string {
	avatar = strings.TrimSpace(avatar)
	if avatar == "" {
		return defaultExternalAvatar
	}
	return avatar
}

func int64String(v int64) string {
	// strconv is kept local to helpers to avoid leaking formatting concerns.
	return strconv.FormatInt(v, 10)
}
