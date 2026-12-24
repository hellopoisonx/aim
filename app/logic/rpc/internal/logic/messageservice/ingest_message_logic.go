package messageservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"

	"github.com/zeromicro/go-zero/core/logx"
)

type IngestMessageLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewIngestMessageLogic(ctx context.Context, svcCtx *svc.ServiceContext) *IngestMessageLogic {
	return &IngestMessageLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *IngestMessageLogic) IngestMessage(in *pb.IngestMessageReq) (*pb.IngestMessageResp, error) {
	if l.svcCtx.MessageService == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "message service is not configured")
	}

	result, err := l.svcCtx.MessageService.IngestMessage(l.ctx, service.IngestMessageInput{
		SenderID:       in.GetSenderId(),
		DeviceID:       in.GetDeviceId(),
		ConversationID: in.GetConversationId(),
		MessageType:    in.GetMessageType(),
		Content:        in.GetContent(),
		ClientMsgID:    in.GetClientMsgId(),
		Mentions:       in.GetMentions(),
	})
	if err != nil {
		return nil, err
	}

	return &pb.IngestMessageResp{
		MessageId:   result.MessageID,
		ClientMsgId: result.ClientMsgID,
		AcceptedAt:  result.AcceptedAt,
	}, nil
}
