package rtcservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type HandleWebhookLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewHandleWebhookLogic(ctx context.Context, svcCtx *svc.ServiceContext) *HandleWebhookLogic {
	return &HandleWebhookLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *HandleWebhookLogic) HandleWebhook(in *pb.HandleWebhookReq) (*pb.HandleWebhookResp, error) {
	if len(in.GetRawBody()) == 0 || in.GetAuthorization() == "" {
		return nil, errorx.NewCodeError(errorx.CodeRTCWebhookInvalid, "invalid livekit webhook")
	}
	if l.svcCtx.RTC == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rtc service not configured")
	}
	result, err := l.svcCtx.RTC.HandleWebhook(l.ctx, in.GetRawBody(), in.GetAuthorization())
	if err != nil {
		return nil, err
	}
	return &pb.HandleWebhookResp{
		EventId:   result.EventID,
		EventType: result.EventType,
		Duplicate: result.Duplicate,
	}, nil
}
