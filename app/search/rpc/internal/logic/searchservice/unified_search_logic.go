package searchservicelogic

import (
	"context"

	"github.com/hellopoisonx/aim/app/search/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/search/rpc/pb"
	"github.com/hellopoisonx/aim/app/search/rpc/service"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

type UnifiedSearchLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewUnifiedSearchLogic(ctx context.Context, svcCtx *svc.ServiceContext) *UnifiedSearchLogic {
	return &UnifiedSearchLogic{ctx: ctx, svcCtx: svcCtx}
}

func (l *UnifiedSearchLogic) UnifiedSearch(in *pb.UnifiedSearchReq) (*pb.UnifiedSearchResp, error) {
	if in.GetUserId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "user_id is required and must be positive")
	}
	if l.svcCtx.SearchService == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "search service not configured")
	}
	results, err := l.svcCtx.SearchService.UnifiedSearch(l.ctx, service.SearchParams{
		UserID:          in.GetUserId(),
		Query:           in.GetQuery(),
		Scopes:          in.GetScopes(),
		ConversationID:  in.GetConversationId(),
		CursorCreatedAt: in.GetCursorCreatedAt(),
		CursorID:        in.GetCursorId(),
		Limit:           in.GetLimit(),
	})
	if err != nil {
		return nil, err
	}
	hits := make([]*pb.SearchHit, 0, len(results.Hits))
	for _, hit := range results.Hits {
		hits = append(hits, &pb.SearchHit{
			SourceType:      hit.SourceType,
			SourceId:        hit.SourceID,
			UserId:          hit.UserID,
			FriendId:        hit.FriendID,
			ConversationId:  hit.ConversationID,
			MessageId:       hit.MessageID,
			SourceCreatedAt: hit.SourceCreatedAt,
			SourceUpdatedAt: hit.SourceUpdatedAt,
		})
	}
	return &pb.UnifiedSearchResp{
		Hits:                hits,
		NextCursorCreatedAt: results.NextCursorCreatedAt,
		NextCursorId:        results.NextCursorID,
		HasMore:             results.HasMore,
	}, nil
}
