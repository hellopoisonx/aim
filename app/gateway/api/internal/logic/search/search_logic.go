package search

import (
	"context"
	"strings"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	searchservice "github.com/hellopoisonx/aim/app/search/rpc/client/searchservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type SearchLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSearchLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SearchLogic {
	return &SearchLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *SearchLogic) Search(req *types.SearchRequest) (resp *types.SearchResponse, err error) {
	userID, err := authctx.RequireUserID(l.ctx)
	if err != nil {
		return nil, err
	}

	var scopes []string
	if req.Scope != "" {
		scopes = strings.Split(req.Scope, ",")
		for i := range scopes {
			scopes[i] = strings.TrimSpace(scopes[i])
		}
	}

	rpcResp, err := l.svcCtx.SearchClient.UnifiedSearch(l.ctx, &searchservice.UnifiedSearchReq{
		UserId:          userID,
		Query:           req.Query,
		Scopes:          scopes,
		ConversationId:  req.ConversationId,
		CursorCreatedAt: req.CursorCreatedAt,
		CursorId:        req.CursorId,
		Limit:           req.Limit,
	})
	if err != nil {
		return nil, errorx.SanitizeGRPCError(l.ctx, "unified search", err)
	}

	return &types.SearchResponse{
		Hits:                mapSearchHits(rpcResp.GetHits()),
		NextCursorCreatedAt: rpcResp.GetNextCursorCreatedAt(),
		NextCursorId:        rpcResp.GetNextCursorId(),
		HasMore:             rpcResp.GetHasMore(),
	}, nil
}

func mapSearchHits(items []*searchservice.SearchHit) []types.SearchHitItem {
	hits := make([]types.SearchHitItem, 0, len(items))
	for _, hit := range items {
		hits = append(hits, types.SearchHitItem{
			SourceType:      hit.GetSourceType(),
			SourceId:        hit.GetSourceId(),
			UserId:          hit.GetUserId(),
			FriendId:        hit.GetFriendId(),
			ConversationId:  hit.GetConversationId(),
			MessageId:       hit.GetMessageId(),
			SourceCreatedAt: hit.GetSourceCreatedAt(),
			SourceUpdatedAt: hit.GetSourceUpdatedAt(),
		})
	}
	return hits
}
