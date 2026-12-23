package rtcservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type JoinCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewJoinCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *JoinCallLogic {
	return &JoinCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *JoinCallLogic) JoinCall(in *pb.JoinCallReq) (*pb.JoinCallResp, error) {
	if in.GetCallId() <= 0 || in.GetUserId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "call_id and user_id must be positive")
	}
	if l.svcCtx.RTC == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc service not configured")
	}
	auth, err := l.svcCtx.RTC.JoinCall(l.ctx, in.GetCallId(), in.GetUserId(), in.GetDeviceId())
	if err != nil {
		return nil, err
	}
	return &pb.JoinCallResp{
		CallId:        auth.CallID,
		ParticipantId: auth.ParticipantID,
		LivekitUrl:    auth.LiveKitURL,
		RoomName:      auth.RoomName,
		Token:         auth.Token,
		ExpiresAt:     unixMilli(auth.ExpiresAt),
	}, nil
}
