package openapibridgeservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/pbconv"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type InstallShadowMemberLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewInstallShadowMemberLogic(ctx context.Context, svcCtx *svc.ServiceContext) *InstallShadowMemberLogic {
	return &InstallShadowMemberLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *InstallShadowMemberLogic) InstallShadowMember(in *pb.InstallShadowMemberReq) (*pb.InstallShadowMemberResp, error) {
	if in.GetOperatorId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "operator_id is required")
	}
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true); err != nil {
		return nil, err
	}
	convSvc := l.svcCtx.ConversationService
	if convSvc == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "conversation service is not configured")
	}
	if membership, ok := convSvc.(interface {
		IsMember(context.Context, int64, int64) (bool, error)
	}); ok {
		already, memberErr := membership.IsMember(l.ctx, in.GetConversationId(), in.GetShadowUserId())
		if memberErr != nil {
			return nil, memberErr
		}
		if already {
			conv, getErr := convSvc.GetConversationByID(l.ctx, in.GetConversationId())
			if getErr != nil {
				return nil, getErr
			}
			members, listErr := convSvc.GetConversationMembers(l.ctx, conv.ID)
			if listErr != nil {
				return nil, listErr
			}
			ids := make([]int64, len(members))
			for i, m := range members {
				ids[i] = m.UserID
			}
			return &pb.InstallShadowMemberResp{Conversation: pbconv.Conversation(conv, ids, conv.Name)}, nil
		}
	}
	conv, err := convSvc.AddGroupMembers(l.ctx, in.GetConversationId(), in.GetOperatorId(), []int64{in.GetShadowUserId()})
	if err != nil {
		return nil, err
	}
	members, err := convSvc.GetConversationMembers(l.ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(members))
	for i, m := range members {
		ids[i] = m.UserID
	}
	return &pb.InstallShadowMemberResp{Conversation: pbconv.Conversation(conv, ids, conv.Name)}, nil
}
