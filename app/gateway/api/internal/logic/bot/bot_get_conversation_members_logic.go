package bot

import (
	"context"

	"github.com/hellopoisonx/aim/app/shared/errorx"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/pbconv"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/hellopoisonx/aim/app/logic/rpc/client/conversationservice"
	"github.com/hellopoisonx/aim/app/shared/botperm"
)

type BotGetConversationMembersLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewBotGetConversationMembersLogic(ctx context.Context, svcCtx *svc.ServiceContext) *BotGetConversationMembersLogic {
	return &BotGetConversationMembersLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *BotGetConversationMembersLogic) BotGetConversationMembers(req *types.BotGetConversationMembersRequest) (*types.BotGetConversationMembersResponse, error) {
	conversationID, client, err := botConversationRequest(l.ctx, l.svcCtx, botperm.ActionConversationMembersRead, req.Id)
	if err != nil {
		return nil, err
	}

	rpcResp, err := client.GetConversationMembersDetail(l.ctx, &conversationservice.GetConversationMembersDetailReq{
		ConversationId: conversationID,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCErrorNoLog(err)
	}

	members := rpcResp.GetMembers()
	items := make([]types.BotMemberDetailItem, 0, len(members))
	for _, m := range members {
		items = append(items, pbconv.BotMember(m))
	}

	return &types.BotGetConversationMembersResponse{Members: items}, nil
}
