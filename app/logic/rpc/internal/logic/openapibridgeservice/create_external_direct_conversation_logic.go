package openapibridgeservicelogic

import (
	"context"
	"strings"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/pbconv"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type CreateExternalDirectConversationLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateExternalDirectConversationLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateExternalDirectConversationLogic {
	return &CreateExternalDirectConversationLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *CreateExternalDirectConversationLogic) CreateExternalDirectConversation(in *pb.CreateExternalDirectConversationReq) (*pb.CreateExternalDirectConversationResp, error) {
	if in.GetOperatorId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "operator_id is required")
	}
	if in.GetOperatorId() == in.GetShadowUserId() {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "operator must be a different user")
	}
	shadow, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true)
	if err != nil {
		return nil, err
	}
	if l.svcCtx.UserInfoService == nil || l.svcCtx.ConversationService == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "conversation service is not configured")
	}
	operator, err := l.svcCtx.UserInfoService.GetUserInfo(l.ctx, in.GetOperatorId())
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.GetName())
	if name == "" {
		name = operator.Nickname + " | " + shadow.Nickname
	}
	avatar := strings.TrimSpace(in.GetAvatar())
	conv, err := l.svcCtx.ConversationService.CreateConversation(l.ctx, sharedconversation.TypeDirect, in.GetOperatorId(), []int64{shadow.ID}, name, avatar)
	if err != nil {
		return nil, err
	}
	members, err := l.svcCtx.ConversationService.GetConversationMembers(l.ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(members))
	for i, m := range members {
		ids[i] = m.UserID
	}
	return &pb.CreateExternalDirectConversationResp{
		Conversation: pbconv.Conversation(conv, ids, shadow.Nickname),
	}, nil
}
