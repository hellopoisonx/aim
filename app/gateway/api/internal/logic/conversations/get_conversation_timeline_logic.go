package conversations

import (
	"context"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/membership"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/pbconv"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/conversationservice"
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

// GetConversationTimeline reads a conversation timeline forward from a cursor.
//
// Large-group clients call it after a PUSH_TIMELINE_CURSOR frame. after_cursor
// is a per-conversation seq, never a read-receipt message_id.
func (l *GetConversationTimelineLogic) GetConversationTimeline(req *types.GetConversationTimelineRequest) (resp *types.GetConversationTimelineResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}

	if req.Id <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "id is required and must be positive")
	}
	if req.AfterCursor < 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "after_cursor must not be negative")
	}

	// The timeline is conversation-scoped data: only members may read it.
	if err := membership.RequireMember(l.ctx, l.svcCtx.LogicConversationClient, req.Id, userID, membership.ActorUser); err != nil {
		return nil, err
	}

	rpcResp, err := l.svcCtx.LogicConversationClient.GetConversationTimeline(l.ctx, &conversationservice.GetConversationTimelineReq{
		ConversationId: req.Id,
		AfterCursor:    req.AfterCursor,
		Limit:          req.Limit,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "get conversation timeline", err)
	}

	messages := make([]types.MessageItem, 0, len(rpcResp.GetMessages()))
	for _, msg := range rpcResp.GetMessages() {
		messages = append(messages, pbconv.Message(msg))
	}

	return &types.GetConversationTimelineResponse{
		Messages:     messages,
		NextCursor:   rpcResp.GetNextCursor(),
		LatestCursor: rpcResp.GetLatestCursor(),
		HasMore:      rpcResp.GetHasMore(),
	}, nil
}
