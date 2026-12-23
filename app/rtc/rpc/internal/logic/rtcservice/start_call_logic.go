package rtcservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type StartCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewStartCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *StartCallLogic {
	return &StartCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *StartCallLogic) StartCall(in *pb.StartCallReq) (*pb.CallResp, error) {
	if in.GetConversationId() <= 0 || in.GetUserId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id and user_id must be positive")
	}
	if l.svcCtx.RTC == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc service not configured")
	}
	call, err := l.svcCtx.RTC.StartCall(l.ctx, in.GetConversationId(), in.GetUserId())
	if err != nil {
		return nil, err
	}
	return &pb.CallResp{Call: callToPB(call)}, nil
}
