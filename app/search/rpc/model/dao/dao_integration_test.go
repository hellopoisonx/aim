package dao

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/search/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const testSearchDSNEnv = "AIM_TEST_SEARCH_POSTGRES_DSN"

func openSearchTestStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv(testSearchDSNEnv)
	if dsn == "" {
		t.Skipf("%s is not set", testSearchDSNEnv)
	}
	db, err := gormdb.Open(dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	applySearchMigrations(t, db)
	require.NoError(t, db.Exec("TRUNCATE TABLE search_documents RESTART IDENTITY").Error)
	return New(db)
}

func applySearchMigrations(t testing.TB, db *gorm.DB) {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "migrations"))
	require.NoError(t, err)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".sql" {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		sqlBytes, readErr := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, readErr)
		require.NoError(t, db.Exec(string(sqlBytes)).Error, "migration %s", name)
	}
}

func ms(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func TestIntegrationSearchVersioningAndTombstone(t *testing.T) {
	store := openSearchTestStore(t)
	ctx := context.Background()

	doc := orm.SearchDocument{
		SourceType: "user", SourceID: "1", UserID: 1, IsPublic: true,
		SourceCreatedAt: ms(1000), SourceUpdatedAt: ms(2000), LastEventID: 10,
	}
	applied, err := store.UpsertVersioned(ctx, doc, "alice example")
	require.NoError(t, err)
	require.True(t, applied)

	// Older event must not roll the index back.
	stale := doc
	stale.SourceUpdatedAt = ms(1500)
	stale.LastEventID = 99
	applied, err = store.UpsertVersioned(ctx, stale, "stale token")
	require.NoError(t, err)
	require.False(t, applied)
	rows, err := store.Search(ctx, SearchQuery{CallerUserID: 1, TokenQuery: "stale", SourceTypes: []string{"user"}, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, rows)

	// Same timestamp with a newer event id is accepted.
	sameTS := doc
	sameTS.SourceUpdatedAt = ms(2000)
	sameTS.LastEventID = 11
	applied, err = store.UpsertVersioned(ctx, sameTS, "alice updated")
	require.NoError(t, err)
	require.True(t, applied)
	rows, err = store.Search(ctx, SearchQuery{CallerUserID: 1, TokenQuery: "updated", SourceTypes: []string{"user"}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)

	// Newer tombstone removes it; older backfill cannot resurrect it.
	require.NoError(t, store.DeleteVersioned(ctx, "user", "1", ms(3000), 12))
	require.NoError(t, store.InsertIgnore(ctx, doc, "alice updated"))
	rows, err = store.Search(ctx, SearchQuery{CallerUserID: 1, TokenQuery: "updated", SourceTypes: []string{"user"}, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, rows)
	got, err := store.GetBySource(ctx, "user", "1")
	require.NoError(t, err)
	require.True(t, got.IsDeleted)
	require.Nil(t, got.SearchVector)
}

func TestIntegrationSearchPermissionScopeAndCursor(t *testing.T) {
	store := openSearchTestStore(t)
	ctx := context.Background()

	// Public user document.
	_, err := store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "user", SourceID: "2", UserID: 2, IsPublic: true,
		SourceCreatedAt: ms(1000), SourceUpdatedAt: ms(1000), LastEventID: 2,
	}, "bob public")
	require.NoError(t, err)
	// Private message visible to user 1 only.
	_, err = store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "message", SourceID: "99", ConversationID: 7, MessageID: 99,
		VisibleUserIDs: pgtypes.Int64Array{1}, SourceCreatedAt: ms(2000), SourceUpdatedAt: ms(2000), LastEventID: 99,
	}, "bob secret")
	require.NoError(t, err)
	// Second message for cursor pagination / conversation filter.
	_, err = store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "message", SourceID: "100", ConversationID: 7, MessageID: 100,
		VisibleUserIDs: pgtypes.Int64Array{1}, SourceCreatedAt: ms(3000), SourceUpdatedAt: ms(3000), LastEventID: 100,
	}, "bob later")
	require.NoError(t, err)

	// User 2 does not see the private message.
	rows, err := store.Search(ctx, SearchQuery{CallerUserID: 2, TokenQuery: "bob", SourceTypes: []string{"message"}, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, rows)
	// User 1 sees both messages, ordered newest first.
	rows, err = store.Search(ctx, SearchQuery{CallerUserID: 1, TokenQuery: "bob", SourceTypes: []string{"message"}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "100", rows[0].SourceID)
	require.Equal(t, "99", rows[1].SourceID)
	// Cursor skips the newest row.
	rows, err = store.Search(ctx, SearchQuery{
		CallerUserID: 1, TokenQuery: "bob", SourceTypes: []string{"message"},
		CursorCreatedAt: ms(3000).UnixMilli(), CursorID: rows[0].ID, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "99", rows[0].SourceID)
	// Conversation filter excludes other conversations while leaving other scopes alone.
	rows, err = store.Search(ctx, SearchQuery{
		CallerUserID: 1, TokenQuery: "bob", SourceTypes: []string{"message", "user"},
		ConversationID: 8, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "user", rows[0].SourceType)

	// Permission refresh updates message visibility without version changes.
	require.NoError(t, store.UpdateConversationMessageVisibility(ctx, 7, []int64{2}))
	rows, err = store.Search(ctx, SearchQuery{CallerUserID: 2, TokenQuery: "bob", SourceTypes: []string{"message"}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2)
}

func TestIntegrationSearchFriendJoinAndApplicationVisibility(t *testing.T) {
	store := openSearchTestStore(t)
	ctx := context.Background()
	_, err := store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "user", SourceID: "2", UserID: 2, IsPublic: true,
		SourceCreatedAt: ms(1000), SourceUpdatedAt: ms(1000), LastEventID: 2,
	}, "bob nickname")
	require.NoError(t, err)
	_, err = store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "friend", SourceID: "1:2", UserID: 1, FriendID: 2,
		VisibleUserIDs: pgtypes.Int64Array{1}, SourceCreatedAt: ms(1000), SourceUpdatedAt: ms(1000), LastEventID: 10,
	}, "")
	require.NoError(t, err)
	_, err = store.UpsertVersioned(ctx, orm.SearchDocument{
		SourceType: "friend_application", SourceID: "1:2", UserID: 1, FriendID: 2,
		VisibleUserIDs: pgtypes.Int64Array{1, 2}, SourceCreatedAt: ms(1000), SourceUpdatedAt: ms(1000), LastEventID: 11,
	}, "")
	require.NoError(t, err)

	// Owner sees both friend and friend_application via joined user index.
	rows, err := store.Search(ctx, SearchQuery{CallerUserID: 1, TokenQuery: "bob", SourceTypes: []string{"friend", "friend_application"}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	// Recipient sees the application but not the owner's friend document.
	rows, err = store.Search(ctx, SearchQuery{CallerUserID: 2, TokenQuery: "bob", SourceTypes: []string{"friend", "friend_application"}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "friend_application", rows[0].SourceType)
	// Third party sees neither.
	rows, err = store.Search(ctx, SearchQuery{CallerUserID: 3, TokenQuery: "bob", SourceTypes: []string{"friend", "friend_application"}, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, rows)
}
