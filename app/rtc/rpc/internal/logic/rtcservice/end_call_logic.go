package rtcservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type EndCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewEndCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *EndCallLogic {
	return &EndCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *EndCallLogic) EndCall(in *pb.EndCallReq) (*pb.EndCallResp, error) {
	if in.GetCallId() <= 0 || in.GetUserId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "call_id and user_id must be positive")
	}
	if l.svcCtx.RTC == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc service not configured")
	}
	result, err := l.svcCtx.RTC.EndCall(l.ctx, in.GetCallId(), in.GetUserId())
	if err != nil {
		return nil, err
	}
	return &pb.EndCallResp{
		CallId:      result.CallID,
		Status:      result.Status,
		EndedAt:     unixMilli(result.EndedAt),
		EndedReason: result.EndedReason,
	}, nil
}
