package openapibridgeservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"
)

type SetShadowStatusLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetShadowStatusLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetShadowStatusLogic {
	return &SetShadowStatusLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *SetShadowStatusLogic) SetShadowStatus(in *pb.SetShadowStatusReq) (*pb.ShadowIdentityResp, error) {
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), false); err != nil {
		return nil, err
	}
	var status shareduser.Status
	switch in.GetStatus() {
	case int32(shareduser.StatusEnabled):
		status = shareduser.StatusEnabled
	case int32(shareduser.StatusDisabled):
		status = shareduser.StatusDisabled
	default:
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "status must be 0 or 1")
	}
	updated, err := l.svcCtx.UserInfoService.UpdateUserInfoStatus(l.ctx, in.GetShadowUserId(), int16(status))
	if err != nil {
		return nil, err
	}
	return shadowResp(updated), nil
}
