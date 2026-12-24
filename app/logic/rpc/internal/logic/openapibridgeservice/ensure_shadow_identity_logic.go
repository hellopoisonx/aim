package openapibridgeservicelogic

import (
	"context"
	"errors"
	"strings"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type EnsureShadowIdentityLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewEnsureShadowIdentityLogic(ctx context.Context, svcCtx *svc.ServiceContext) *EnsureShadowIdentityLogic {
	return &EnsureShadowIdentityLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *EnsureShadowIdentityLogic) EnsureShadowIdentity(in *pb.EnsureShadowIdentityReq) (*pb.ShadowIdentityResp, error) {
	id := in.GetShadowUserId()
	if id <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "shadow_user_id is required")
	}
	nickname := normalizeNickname(id, in.GetNickname())
	avatar := normalizeAvatar(in.GetAvatar())
	email := strings.TrimSpace(in.GetEmail())
	if email == "" {
		email = "openapi-" + int64String(id) + "@external.aim"
	}

	info, err := l.svcCtx.DAO.GetUserInfoByID(l.ctx, id)
	if err == nil {
		if info.UserType != "" && info.UserType != "external" {
			return nil, errorx.NewCodeError(errorx.CodeConflict, "shadow identity id is already used")
		}
		updated, updateErr := l.svcCtx.UserInfoService.UpdateUserInfoProfile(l.ctx, id, nickname, avatar)
		if updateErr != nil {
			return nil, updateErr
		}
		return shadowResp(updated), nil
	}
	if !errors.Is(err, dao.ErrNotFound) {
		return nil, err
	}

	created, err := l.svcCtx.DAO.CreateExternalUserProfile(l.ctx, id, email, nickname, avatar)
	if err != nil {
		if errors.Is(err, dao.ErrDuplicateKey) {
			// A retried provisioning call may race the initial insert; read the
			// row and enforce the same external-only rule.
			existing, getErr := l.svcCtx.DAO.GetUserInfoByID(l.ctx, id)
			if getErr != nil {
				return nil, errorx.NewCodeError(errorx.CodeBadInput, "shadow email or id already exists")
			}
			if existing.UserType != "external" {
				return nil, errorx.NewCodeError(errorx.CodeConflict, "shadow identity id is already used")
			}
			return shadowResp(existing), nil
		}
		return nil, err
	}
	return shadowResp(created), nil
}

var _ = service.ErrUserNotFound
