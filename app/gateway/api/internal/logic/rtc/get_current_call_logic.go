package rtc

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	rtcservice "github.com/hellopoisonx/aim/app/rtc/rpc/client/rtcservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type GetCurrentCallLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetCurrentCallLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetCurrentCallLogic {
	return &GetCurrentCallLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetCurrentCallLogic) GetCurrentCall(req *types.GetCurrentCallRequest) (*types.RtcCallResponse, error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}
	if l.svcCtx.RtcClient == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc client not configured")
	}
	resp, err := l.svcCtx.RtcClient.GetCurrentCall(l.ctx, &rtcservice.GetCurrentCallReq{
		ConversationId: req.ConversationId,
		UserId:         userID,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "get current rtc call", err)
	}
	return &types.RtcCallResponse{Call: callItemFromPB(resp.GetCall())}, nil
}
