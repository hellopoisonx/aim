package rtc

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	rtcservice "github.com/hellopoisonx/aim/app/rtc/rpc/client/rtcservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type JoinCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewJoinCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *JoinCallLogic {
	return &JoinCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *JoinCallLogic) JoinCall(req *types.JoinCallRequest) (*types.RtcJoinCallResponse, error) {
	identity, err := authctx.RequireIdentity(l.ctx)
	if err != nil {
		return nil, err
	}
	if l.svcCtx.RtcClient == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc client not configured")
	}
	resp, err := l.svcCtx.RtcClient.JoinCall(l.ctx, &rtcservice.JoinCallReq{
		CallId:   req.CallId,
		UserId:   identity.UserID,
		DeviceId: identity.DeviceID,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "join rtc call", err)
	}
	return &types.RtcJoinCallResponse{
		CallId:        resp.GetCallId(),
		ParticipantId: resp.GetParticipantId(),
		LivekitUrl:    resp.GetLivekitUrl(),
		RoomName:      resp.GetRoomName(),
		Token:         resp.GetToken(),
		ExpiresAt:     resp.GetExpiresAt(),
	}, nil
}
