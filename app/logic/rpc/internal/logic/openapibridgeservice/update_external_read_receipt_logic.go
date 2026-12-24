package openapibridgeservicelogic

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	conversationservicelogic "github.com/hellopoisonx/aim/app/logic/rpc/internal/logic/conversationservice"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	"github.com/zeromicro/go-zero/core/logc"
)

type UpdateExternalReadReceiptLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewUpdateExternalReadReceiptLogic(ctx context.Context, svcCtx *svc.ServiceContext) *UpdateExternalReadReceiptLogic {
	return &UpdateExternalReadReceiptLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *UpdateExternalReadReceiptLogic) UpdateExternalReadReceipt(in *pb.UpdateExternalReadReceiptReq) (*pb.UpdateReadReceiptResp, error) {
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true); err != nil {
		return nil, err
	}
	if err := requireConversationMember(l.ctx, l.svcCtx, in.GetConversationId(), in.GetShadowUserId()); err != nil {
		return nil, err
	}
	resp, err := conversationservicelogic.NewUpdateReadReceiptLogic(l.ctx, l.svcCtx).UpdateReadReceipt(&pb.UpdateReadReceiptReq{
		ConversationId: in.GetConversationId(), UserId: in.GetShadowUserId(), LastReadMessageId: in.GetLastReadMessageId(),
	})
	if err != nil {
		return nil, err
	}
	l.publishReadReceipt(in.GetConversationId(), in.GetShadowUserId(), in.GetLastReadMessageId(), resp.GetReadState().GetUpdatedAt())
	return resp, nil
}

func (l *UpdateExternalReadReceiptLogic) publishReadReceipt(conversationID, shadowUserID, lastReadMessageID, updatedAt int64) {
	if l.svcCtx == nil || l.svcCtx.ReadReceiptProducer == nil {
		logc.Alert(l.ctx, fmt.Sprintf("openapi bridge read receipt for conversation %d not published: producer is not configured", conversationID))
		return
	}
	event := events.ReadReceiptEvent{
		TraceContextFields: tracing.InjectTraceContext(l.ctx),
		FromUserID:         shadowUserID, ConversationID: conversationID,
		LastReadMessageID: lastReadMessageID, UpdatedAt: updatedAt,
	}
	body, err := json.Marshal(event)
	if err != nil {
		logc.Alert(l.ctx, fmt.Sprintf("openapi bridge read receipt marshal failed: %v", err))
		return
	}
	topic := l.svcCtx.Config.ReadReceiptProducerConf.Topic
	if topic == "" {
		topic = events.TopicReadReceipt
	}
	key := strconv.FormatInt(conversationID, 10)
	if err := l.svcCtx.ReadReceiptProducer.Publish(l.ctx, rocketmq.Message{
		Topic: topic, Key: key, ShardingKey: key, Body: body,
	}); err != nil {
		logc.Alert(l.ctx, fmt.Sprintf("openapi bridge read receipt publish failed for conversation %d: %v", conversationID, err))
	}
}
