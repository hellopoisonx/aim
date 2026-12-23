package rtc

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	rtcservice "github.com/hellopoisonx/aim/app/rtc/rpc/client/rtcservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type StartCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewStartCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *StartCallLogic {
	return &StartCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *StartCallLogic) StartCall(req *types.StartCallRequest) (*types.RtcCallResponse, error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	if l.svcCtx.RtcClient == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc client not configured")
	}
	resp, err := l.svcCtx.RtcClient.StartCall(l.ctx, &rtcservice.StartCallReq{
		ConversationId: req.ConversationId,
		UserId:         userID,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "start rtc call", err)
	}
	return &types.RtcCallResponse{Call: callItemFromPB(resp.GetCall())}, nil
}
