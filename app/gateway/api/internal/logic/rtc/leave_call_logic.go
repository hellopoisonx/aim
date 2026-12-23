package rtc

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	rtcservice "github.com/hellopoisonx/aim/app/rtc/rpc/client/rtcservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type LeaveCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewLeaveCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *LeaveCallLogic {
	return &LeaveCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *LeaveCallLogic) LeaveCall(req *types.LeaveCallRequest) (*types.RtcLeaveCallResponse, error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	if l.svcCtx.RtcClient == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc client not configured")
	}
	resp, err := l.svcCtx.RtcClient.LeaveCall(l.ctx, &rtcservice.LeaveCallReq{
		CallId:        req.CallId,
		UserId:        userID,
		ParticipantId: req.ParticipantId,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "leave rtc call", err)
	}
	return &types.RtcLeaveCallResponse{
		CallId:        resp.GetCallId(),
		ParticipantId: resp.GetParticipantId(),
		LeftAt:        resp.GetLeftAt(),
	}, nil
}
