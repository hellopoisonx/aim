package openapibridgeservicelogic

import (
	"context"
	"errors"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type UninstallShadowMemberLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewUninstallShadowMemberLogic(ctx context.Context, svcCtx *svc.ServiceContext) *UninstallShadowMemberLogic {
	return &UninstallShadowMemberLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *UninstallShadowMemberLogic) UninstallShadowMember(in *pb.UninstallShadowMemberReq) (*pb.UninstallShadowMemberResp, error) {
	if in.GetOperatorId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "operator_id is required")
	}
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), false); err != nil {
		return nil, err
	}
	convSvc := l.svcCtx.ConversationService
	if convSvc == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "conversation service is not configured")
	}
	conv, err := convSvc.GetConversationByID(l.ctx, in.GetConversationId())
	if err != nil {
		return nil, err
	}
	membership, hasMembership := convSvc.(interface {
		IsMember(context.Context, int64, int64) (bool, error)
		RemoveDirectExternalMember(context.Context, int64, int64, int64) error
	})
	if !hasMembership {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "conversation membership operations are not available")
	}
	member, err := membership.IsMember(l.ctx, conv.ID, in.GetShadowUserId())
	if err != nil {
		return nil, err
	}
	if !member {
		return &pb.UninstallShadowMemberResp{}, nil
	}
	if conv.ConversationType == sharedconversation.TypeDirect {
		err = membership.RemoveDirectExternalMember(l.ctx, conv.ID, in.GetShadowUserId(), in.GetOperatorId())
	} else {
		err = convSvc.RemoveGroupMembers(l.ctx, conv.ID, in.GetOperatorId(), []int64{in.GetShadowUserId()})
	}
	if err != nil && !errorsIsNotMember(err) {
		return nil, err
	}
	return &pb.UninstallShadowMemberResp{}, nil
}

func errorsIsNotMember(err error) bool {
	return errors.Is(err, service.ErrNotMember)
}
