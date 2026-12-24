package openapibridgeservicelogic

import (
	"context"
	"strings"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
)

type SyncShadowProfileLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSyncShadowProfileLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SyncShadowProfileLogic {
	return &SyncShadowProfileLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *SyncShadowProfileLogic) SyncShadowProfile(in *pb.SyncShadowProfileReq) (*pb.ShadowIdentityResp, error) {
	info, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), false)
	if err != nil {
		return nil, err
	}
	nickname := strings.TrimSpace(in.GetNickname())
	if nickname == "" {
		nickname = info.Nickname
	}
	avatar := strings.TrimSpace(in.GetAvatar())
	if avatar == "" {
		avatar = info.Avatar
	}
	updated, err := l.svcCtx.UserInfoService.UpdateUserInfoProfile(l.ctx, info.ID, nickname, avatar)
	if err != nil {
		return nil, err
	}
	return shadowResp(updated), nil
}
