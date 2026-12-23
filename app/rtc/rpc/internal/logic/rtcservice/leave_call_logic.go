package rtcservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type LeaveCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewLeaveCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *LeaveCallLogic {
	return &LeaveCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *LeaveCallLogic) LeaveCall(in *pb.LeaveCallReq) (*pb.LeaveCallResp, error) {
	if in.GetCallId() <= 0 || in.GetUserId() <= 0 || in.GetParticipantId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "call_id, user_id and participant_id must be positive")
	}
	if l.svcCtx.RTC == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc service not configured")
	}
	result, err := l.svcCtx.RTC.LeaveCall(l.ctx, in.GetCallId(), in.GetUserId(), in.GetParticipantId())
	if err != nil {
		return nil, err
	}
	return &pb.LeaveCallResp{
		CallId:        result.CallID,
		ParticipantId: result.ParticipantID,
		LeftAt:        unixMilli(result.LeftAt),
	}, nil
}
