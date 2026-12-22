package searchservicelogic

import (
	"context"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/search/rpc/internal/svc"
	searchdao "github.com/hellopoisonx/aim/app/search/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/search/rpc/pb"
	searchservice "github.com/hellopoisonx/aim/app/search/rpc/service"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/stretchr/testify/require"
)

type stubSearchQuerier struct {
	rows []searchdao.SearchHitRow
}

func (s *stubSearchQuerier) Search(context.Context, searchdao.SearchQuery) ([]searchdao.SearchHitRow, error) {
	return s.rows, nil
}

func TestUnifiedSearchLogicMapsReferenceHits(t *testing.T) {
	t.Parallel()
	svcCtx := &svc.ServiceContext{
		SearchService: searchservice.NewSearchService(&stubSearchQuerier{rows: []searchdao.SearchHitRow{{
			ID:              5,
			SourceType:      "friend_application",
			SourceID:        "1:2",
			UserID:          1,
			FriendID:        2,
			SourceCreatedAt: testTimeMillis(1000),
			SourceUpdatedAt: testTimeMillis(2000),
		}}}, searchservice.NewTextCleaner()),
	}
	resp, err := NewUnifiedSearchLogic(context.Background(), svcCtx).UnifiedSearch(&pb.UnifiedSearchReq{
		UserId: 1,
		Query:  "alice",
		Scopes: []string{"friend_applications"},
	})
	require.NoError(t, err)
	require.Len(t, resp.GetHits(), 1)
	hit := resp.GetHits()[0]
	require.Equal(t, "friend_application", hit.GetSourceType())
	require.Equal(t, "1:2", hit.GetSourceId())
	require.Equal(t, int64(1), hit.GetUserId())
	require.Equal(t, int64(2), hit.GetFriendId())
	require.Equal(t, int64(1000), hit.GetSourceCreatedAt())
	require.Equal(t, int64(2000), hit.GetSourceUpdatedAt())
}

func TestUnifiedSearchLogicValidatesUserID(t *testing.T) {
	t.Parallel()
	_, err := NewUnifiedSearchLogic(context.Background(), &svc.ServiceContext{}).UnifiedSearch(&pb.UnifiedSearchReq{Query: "x"})
	var codeErr *errorx.CodeError
	require.ErrorAs(t, err, &codeErr)
	require.Equal(t, errorx.CodeBadInput, codeErr.Code)
}

func testTimeMillis(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}
