package openapibridgeservicelogic

import (
	"context"
	"encoding/json"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type GetExternalConversationMessagesLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetExternalConversationMessagesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetExternalConversationMessagesLogic {
	return &GetExternalConversationMessagesLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *GetExternalConversationMessagesLogic) GetExternalConversationMessages(in *pb.GetExternalConversationMessagesReq) (*pb.GetExternalConversationMessagesResp, error) {
	if _, err := requireExternalShadow(l.ctx, l.svcCtx, in.GetShadowUserId(), true); err != nil {
		return nil, err
	}
	if err := requireConversationMember(l.ctx, l.svcCtx, in.GetConversationId(), in.GetShadowUserId()); err != nil {
		return nil, err
	}
	convSvc := l.svcCtx.ConversationService
	if convSvc == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "conversation service is not configured")
	}
	page, err := convSvc.GetConversationMessages(l.ctx, in.GetConversationId(), in.GetDirection(), in.GetCursorId(), in.GetLimit())
	if err != nil {
		return nil, err
	}

	senderCache := make(map[int64]*pb.SenderInfo)
	items := make([]*pb.MessageItem, 0, len(page.Messages))
	for _, msg := range page.Messages {
		sender, ok := senderCache[msg.SenderID]
		if !ok {
			sender, err = externalMessageSenderInfo(l.ctx, l.svcCtx, msg.SenderID)
			if err != nil {
				return nil, err
			}
			senderCache[msg.SenderID] = sender
		}
		clientMsgID := ""
		if msg.ClientMsgID != nil {
			clientMsgID = *msg.ClientMsgID
		}
		items = append(items, &pb.MessageItem{
			Id:             msg.ID,
			ConversationId: msg.ConversationID,
			SenderId:       msg.SenderID,
			SenderInfo:     sender,
			MessageType:    msg.MessageType,
			Content:        externalMessageContent(msg.Content),
			ClientMsgId:    clientMsgID,
			CreatedAt:      msg.CreatedAt.UnixMilli(),
			Mentions:       service.ParseMentionsJSON(msg.Mentions),
			IsSystem:       msg.SenderID == 0 && msg.MessageType == service.MessageTypeSystem,
			Seq:            msg.Seq,
		})
	}
	return &pb.GetExternalConversationMessagesResp{
		Messages:     items,
		NextCursorId: page.NextCursorID,
		HasMore:      page.HasMore,
	}, nil
}

func externalMessageSenderInfo(ctx context.Context, svcCtx *svc.ServiceContext, userID int64) (*pb.SenderInfo, error) {
	if userID == 0 {
		return &pb.SenderInfo{Name: sharedconversation.SystemSenderName, Email: sharedconversation.SystemSenderEmail}, nil
	}
	if userID < 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "sender_id must be non-negative")
	}
	if svcCtx.UserInfoService == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "user service is not configured")
	}
	info, err := svcCtx.UserInfoService.GetUserInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &pb.SenderInfo{Name: info.Nickname, Email: info.Email}, nil
}

func externalMessageContent(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var content string
	if err := json.Unmarshal(raw, &content); err == nil {
		return content
	}
	return string(raw)
}
