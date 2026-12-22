package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/search/rpc/model/dao"
)

var (
	benchTokens string
	benchResult *SearchResults
)

func BenchmarkTextCleanerQueryTokens(b *testing.B) {
	cleaner := NewTextCleaner()
	cases := []struct {
		name  string
		query string
	}{
		{"english", "alice team meeting"},
		{"chinese", "聚合搜索性能测试"},
		{"mixed", "AIM 聚合搜索 unified-search 2026"},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchTokens = cleaner.QueryTokens(tc.query)
			}
		})
	}
}

func BenchmarkTextCleanerClean(b *testing.B) {
	cleaner := NewTextCleaner()
	attachment := `{"original":{"name":"季度报告.pdf","mime":"application/pdf"},"kind":"file","object_key":"secret/object/key"}`
	cases := []struct {
		name        string
		contentType string
		fields      []string
	}{
		{"message", "text", []string{"hello 聚合搜索 benchmark message"}},
		{"attachment", "attachment", []string{attachment}},
		{"system", "system", []string{`{"event":"member_joined","name":"研发群","target_names":["Alice","Bob"]}`}},
		{"tags", "tags", []string{"核心团队", "backend"}},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchTokens = cleaner.Clean(tc.contentType, tc.fields)
			}
		})
	}
}

type benchSearchQuerier struct {
	rows []dao.SearchHitRow
}

func (b *benchSearchQuerier) Search(_ context.Context, _ dao.SearchQuery) ([]dao.SearchHitRow, error) {
	return b.rows, nil
}

func benchRows(n int) []dao.SearchHitRow {
	base := time.UnixMilli(1_700_000_000_000)
	rows := make([]dao.SearchHitRow, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, dao.SearchHitRow{
			ID:              int64(n - i),
			SourceType:      "message",
			SourceID:        strings.Repeat("1", 3) + string(rune('0'+i%10)),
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

func BenchmarkSearchServiceUnifiedSearch(b *testing.B) {
	rows := benchRows(20)
	svc := NewSearchService(&benchSearchQuerier{rows: rows}, NewTextCleaner())
	cases := []struct {
		name   string
		params SearchParams
	}{
		{
			"all_scopes",
			SearchParams{UserID: 42, Query: "alice team", Limit: 20},
		},
		{
			"messages_conversation",
			SearchParams{UserID: 42, Query: "聚合搜索", Scopes: []string{"messages"}, ConversationID: 7, Limit: 20},
		},
		{
			"pagination",
			SearchParams{
				UserID: 42, Query: "alice", Scopes: []string{"users", "friends"},
				CursorCreatedAt: 1_700_000_000_000, CursorID: 10, Limit: 50,
			},
		},
		{
			"empty_token_query",
			SearchParams{UserID: 42, Query: "...", Limit: 20},
		},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			ctx := context.Background()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res, err := svc.UnifiedSearch(ctx, tc.params)
				if err != nil {
					b.Fatal(err)
				}
				benchResult = res
			}
		})
	}
}

func BenchmarkSearchServiceUnifiedSearchParallel(b *testing.B) {
	rows := benchRows(20)
	svc := NewSearchService(&benchSearchQuerier{rows: rows}, NewTextCleaner())
	params := SearchParams{UserID: 42, Query: "alice team", Limit: 20}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		ctx := context.Background()
		for pb.Next() {
			res, err := svc.UnifiedSearch(ctx, params)
			if err != nil {
				b.Fatal(err)
			}
			benchResult = res
		}
	})
}
