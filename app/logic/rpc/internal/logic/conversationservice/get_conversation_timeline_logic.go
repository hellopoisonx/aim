package conversationservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type GetConversationTimelineLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetConversationTimelineLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetConversationTimelineLogic {
	return &GetConversationTimelineLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetConversationTimeline reads messages forward from a timeline cursor.
//
// Large-group clients call it after a PUSH_TIMELINE_CURSOR frame. The response
// fills sender_info and leaves read_details empty: read details cost one row per
// member per message, which is the wrong shape for a group large enough to need
// cursor pushes. Read state arrives through PUSH_READ_RECEIPT and the history
// endpoint's read_states.
func (l *GetConversationTimelineLogic) GetConversationTimeline(in *pb.GetConversationTimelineReq) (*pb.GetConversationTimelineResp, error) {
	if in.GetConversationId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id is required and must be positive")
	}

	convSvc := l.svcCtx.ConversationService
	if convSvc == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "conversation service is not configured")
	}

	page, err := convSvc.GetConversationTimeline(l.ctx, in.GetConversationId(), in.GetAfterCursor(), in.GetLimit())
	if err != nil {
		return nil, err
	}

	senderInfoCache := make(map[int64]*pb.SenderInfo)
	pbMessages := make([]*pb.MessageItem, 0, len(page.Messages))
	for _, msg := range page.Messages {
		senderInfo, ok := senderInfoCache[msg.SenderID]
		if !ok {
			senderInfo, err = senderInfoForUser(l.ctx, l.svcCtx, msg.SenderID)
			if err != nil {
				return nil, err
			}
			senderInfoCache[msg.SenderID] = senderInfo
		}

		clientMsgID := ""
		if msg.ClientMsgID != nil {
			clientMsgID = *msg.ClientMsgID
		}

		pbMessages = append(pbMessages, &pb.MessageItem{
			Id:             msg.ID,
			ConversationId: msg.ConversationID,
			SenderId:       msg.SenderID,
			SenderInfo:     senderInfo,
			MessageType:    msg.MessageType,
			Content:        messageContentFromJSONB(msg.Content),
			ClientMsgId:    clientMsgID,
			CreatedAt:      msg.CreatedAt.UnixMilli(),
			Mentions:       service.ParseMentionsJSON(msg.Mentions),
			IsSystem:       msg.SenderID == 0 && msg.MessageType == service.MessageTypeSystem,
			Seq:            msg.Seq,
		})
	}

	return &pb.GetConversationTimelineResp{
		Messages:     pbMessages,
		NextCursor:   page.NextCursor,
		LatestCursor: page.LatestCursor,
		HasMore:      page.HasMore,
	}, nil
}
