package searchservicelogic

import (
	"context"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/search/rpc/internal/svc"
	searchdao "github.com/hellopoisonx/aim/app/search/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/search/rpc/pb"
	searchservice "github.com/hellopoisonx/aim/app/search/rpc/service"
)

var benchUnifiedResp *pb.UnifiedSearchResp

func benchmarkRows(n int) []searchdao.SearchHitRow {
	base := time.UnixMilli(1_700_000_000_000)
	rows := make([]searchdao.SearchHitRow, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, searchdao.SearchHitRow{
			ID:              int64(n - i),
			SourceType:      "message",
			SourceID:        "message-" + string(rune('a'+i%26)),
			UserID:          int64(i + 1),
			FriendID:        int64(i + 2),
			ConversationID:  7,
			MessageID:       int64(1000 + i),
			SourceCreatedAt: base.Add(time.Duration(-i) * time.Second),
			SourceUpdatedAt: base.Add(time.Duration(-i) * time.Second),
		})
	}
	return rows
}

func BenchmarkUnifiedSearchLogic(b *testing.B) {
	store := &stubSearchQuerier{rows: benchmarkRows(20)}
	svcCtx := &svc.ServiceContext{
		SearchService: searchservice.NewSearchService(store, searchservice.NewTextCleaner()),
	}
	logic := NewUnifiedSearchLogic(context.Background(), svcCtx)
	cases := []struct {
		name string
		req  *pb.UnifiedSearchReq
	}{
		{
			"all_scopes",
			&pb.UnifiedSearchReq{UserId: 1, Query: "alice team", Limit: 20},
		},
		{
			"messages_pagination",
			&pb.UnifiedSearchReq{
				UserId: 1, Query: "聚合搜索", Scopes: []string{"messages"},
				ConversationId: 7, CursorCreatedAt: 1_700_000_000_000,
				CursorId: 10, Limit: 50,
			},
		},
		{
			"empty_results",
			&pb.UnifiedSearchReq{UserId: 1, Query: "no-hit", Scopes: []string{"users"}},
		},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				resp, err := logic.UnifiedSearch(tc.req)
				if err != nil {
					b.Fatal(err)
				}
				benchUnifiedResp = resp
			}
		})
	}
}
