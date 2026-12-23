package rtc

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	rtcservice "github.com/hellopoisonx/aim/app/rtc/rpc/client/rtcservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type HandleRTCWebhookLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewHandleRTCWebhookLogic(ctx context.Context, svcCtx *svc.ServiceContext) *HandleRTCWebhookLogic {
	return &HandleRTCWebhookLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *HandleRTCWebhookLogic) HandleRTCWebhook(rawBody []byte, authorization string) (*types.RtcWebhookResponse, error) {
	if l.svcCtx.RtcClient == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc client not configured")
	}
	if len(rawBody) == 0 || authorization == "" {
		return nil, errorx.NewCodeError(errorx.CodeRTCWebhookInvalid, "invalid livekit webhook")
	}
	if _, err := l.svcCtx.RtcClient.HandleWebhook(l.ctx, &rtcservice.HandleWebhookReq{
		RawBody:       rawBody,
		Authorization: authorization,
	}); err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "handle livekit webhook", err)
	}
	return &types.RtcWebhookResponse{Received: true}, nil
}
