package dao

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/search/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
)

var benchSearchRows []SearchHitRow

// BenchmarkIntegrationSearchQuery measures the real SQL path (permission
// filter + tsvector match + friend/application joins + cursor ordering) against
// a seeded search_documents table. It is skipped unless
// AIM_TEST_SEARCH_POSTGRES_DSN is set, matching the integration test setup.
func BenchmarkIntegrationSearchQuery(b *testing.B) {
	dsn := os.Getenv(testSearchDSNEnv)
	if dsn == "" {
		b.Skipf("%s is not set", testSearchDSNEnv)
	}
	db, err := gormdb.Open(dsn)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	applySearchMigrations(b, db)
	if err := db.Exec("TRUNCATE TABLE search_documents RESTART IDENTITY").Error; err != nil {
		b.Fatal(err)
	}
	store := New(db)
	ctx := context.Background()

	base := time.UnixMilli(1_700_000_000_000)
	const (
		userCount    = 200
		messageCount = 1000
	)
	seed := func(doc orm.SearchDocument, tokens string) {
		b.Helper()
		if _, seedErr := store.UpsertVersioned(ctx, doc, tokens); seedErr != nil {
			b.Fatal(seedErr)
		}
	}
	for i := 0; i < userCount; i++ {
		created := base.Add(time.Duration(i) * time.Second)
		seed(orm.SearchDocument{
			SourceType: "user", SourceID: fmt.Sprintf("%d", 100+i), UserID: int64(100 + i),
			IsPublic: true, SourceCreatedAt: created, SourceUpdatedAt: created,
			LastEventID: int64(i + 1),
		}, fmt.Sprintf("alice benchmark user%d", i))
	}
	for i := 0; i < messageCount; i++ {
		created := base.Add(time.Duration(i) * time.Second)
		seed(orm.SearchDocument{
			SourceType: "message", SourceID: fmt.Sprintf("%d", 10000+i),
			ConversationID: 7, MessageID: int64(10000 + i),
			VisibleUserIDs:  pgtypes.Int64Array{1, 2, 3},
			SourceCreatedAt: created, SourceUpdatedAt: created,
			LastEventID: int64(10000 + i),
		}, fmt.Sprintf("alice benchmark message%d 聚合搜索", i))
	}
	_, err = store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "user", SourceID: "100", UserID: 100, IsPublic: true,
		SourceCreatedAt: base.Add(time.Second), SourceUpdatedAt: base.Add(time.Second),
		LastEventID: 999999,
	}, "bob target")
	if err != nil {
		b.Fatal(err)
	}
	_, err = store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "friend", SourceID: "1:100", UserID: 1, FriendID: 100,
		VisibleUserIDs:  pgtypes.Int64Array{1},
		SourceCreatedAt: base.Add(2 * time.Second), SourceUpdatedAt: base.Add(2 * time.Second),
		LastEventID: 1000000,
	}, "")
	if err != nil {
		b.Fatal(err)
	}
	_, err = store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "friend_application", SourceID: "1:100", UserID: 1, FriendID: 100,
		VisibleUserIDs:  pgtypes.Int64Array{1, 100},
		SourceCreatedAt: base.Add(3 * time.Second), SourceUpdatedAt: base.Add(3 * time.Second),
		LastEventID: 1000001,
	}, "")
	if err != nil {
		b.Fatal(err)
	}

	allScopes := []string{"user", "friend", "conversation", "message", "friend_application"}
	cases := []struct {
		name  string
		query SearchQuery
	}{
		{
			"all_scopes",
			SearchQuery{CallerUserID: 1, TokenQuery: "alice benchmark", SourceTypes: allScopes, Limit: 21},
		},
		{
			"users_only",
			SearchQuery{CallerUserID: 1, TokenQuery: "alice benchmark", SourceTypes: []string{"user"}, Limit: 21},
		},
		{
			"messages_conversation",
			SearchQuery{
				CallerUserID: 1, TokenQuery: "alice benchmark 聚合搜索",
				SourceTypes: []string{"message"}, ConversationID: 7, Limit: 21,
			},
		},
		{
			"joined_friend_and_application",
			SearchQuery{
				CallerUserID: 1, TokenQuery: "bob target",
				SourceTypes: []string{"friend", "friend_application"}, Limit: 21,
			},
		},
		{
			"cursor_page",
			SearchQuery{
				CallerUserID: 1, TokenQuery: "alice benchmark", SourceTypes: allScopes,
				CursorCreatedAt: base.Add(500 * time.Second).UnixMilli(), CursorID: 900, Limit: 21,
			},
		},
		{
			"no_hit",
			SearchQuery{
				CallerUserID: 1, TokenQuery: "zzmissq", SourceTypes: allScopes, Limit: 21,
			},
		},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rows, searchErr := store.Search(ctx, tc.query)
				if searchErr != nil {
					b.Fatal(searchErr)
				}
				benchSearchRows = rows
			}
		})
	}
}
