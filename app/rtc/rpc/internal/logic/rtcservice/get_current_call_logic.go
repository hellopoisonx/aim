package rtcservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type GetCurrentCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetCurrentCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetCurrentCallLogic {
	return &GetCurrentCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetCurrentCallLogic) GetCurrentCall(in *pb.GetCurrentCallReq) (*pb.CallResp, error) {
	if in.GetConversationId() <= 0 || in.GetUserId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id and user_id must be positive")
	}
	if l.svcCtx.RTC == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc service not configured")
	}
	call, err := l.svcCtx.RTC.GetCurrentCall(l.ctx, in.GetConversationId(), in.GetUserId())
	if err != nil {
		return nil, err
	}
	return &pb.CallResp{Call: callToPB(call)}, nil
}
