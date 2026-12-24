package openapibridgeservicelogic

import (
	"context"
	"fmt"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type IngestExternalMessageLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewIngestExternalMessageLogic(ctx context.Context, svcCtx *svc.ServiceContext) *IngestExternalMessageLogic {
	return &IngestExternalMessageLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *IngestExternalMessageLogic) IngestExternalMessage(in *pb.IngestExternalMessageReq) (*pb.IngestExternalMessageResp, error) {
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true); err != nil {
		return nil, err
	}
	if err := requireConversationMember(l.ctx, l.svcCtx, in.GetConversationId(), in.GetShadowUserId()); err != nil {
		return nil, err
	}
	if l.svcCtx.MessageService == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "message service is not configured")
	}
	result, err := l.svcCtx.MessageService.IngestMessage(l.ctx, service.IngestMessageInput{
		SenderID:       in.GetShadowUserId(),
		DeviceID:       fmt.Sprintf("openapi:%d", in.GetAppId()),
		ConversationID: in.GetConversationId(),
		MessageType:    in.GetMessageType(),
		Content:        in.GetContent(),
		ClientMsgID:    in.GetClientMsgId(),
		Mentions:       in.GetMentions(),
	})
	if err != nil {
		return nil, err
	}
	return &pb.IngestExternalMessageResp{
		MessageId: result.MessageID, ClientMsgId: result.ClientMsgID, AcceptedAt: result.AcceptedAt,
	}, nil
}
