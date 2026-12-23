package rtc

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	rtcservice "github.com/hellopoisonx/aim/app/rtc/rpc/client/rtcservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type EndCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewEndCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *EndCallLogic {
	return &EndCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *EndCallLogic) EndCall(req *types.EndCallRequest) (*types.RtcEndCallResponse, error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	if l.svcCtx.RtcClient == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc client not configured")
	}
	resp, err := l.svcCtx.RtcClient.EndCall(l.ctx, &rtcservice.EndCallReq{
		CallId: req.CallId,
		UserId: userID,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "end rtc call", err)
	}
	return &types.RtcEndCallResponse{
		CallId:      resp.GetCallId(),
		Status:      resp.GetStatus(),
		EndedAt:     resp.GetEndedAt(),
		EndedReason: resp.GetEndedReason(),
	}, nil
}
