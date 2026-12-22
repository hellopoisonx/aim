package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/hellopoisonx/aim/app/search/rpc/model/dao"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type fakeSearchQuerier struct {
	got   dao.SearchQuery
	rows  []dao.SearchHitRow
	err   error
	calls int
}

func (f *fakeSearchQuerier) Search(_ context.Context, q dao.SearchQuery) ([]dao.SearchHitRow, error) {
	f.calls++
	f.got = q
	return f.rows, f.err
}

func TestParseScopesIncludesFriendApplications(t *testing.T) {
	t.Parallel()
	got, err := ParseScopes([]string{" Users ", "friend_applications", "users"})
	require.NoError(t, err)
	require.Equal(t, []string{"user", "friend_application"}, got)

	all, err := ParseScopes(nil)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"user", "friend", "conversation", "message", "friend_application"}, all)

	_, err = ParseScopes([]string{"bogus"})
	require.Error(t, err)
}

func TestSearchServiceEmptyQuery(t *testing.T) {
	t.Parallel()
	store := &fakeSearchQuerier{}
	svc := NewSearchService(store, NewTextCleaner())
	_, err := svc.UnifiedSearch(context.Background(), SearchParams{UserID: 1, Query: "   "})
	require.ErrorIs(t, err, ErrSearchQueryEmpty)
	_, err = svc.UnifiedSearch(context.Background(), SearchParams{UserID: 0, Query: "x"})
	require.Error(t, err)
}

func TestSearchServiceNormalizesQueryAndPagination(t *testing.T) {
	t.Parallel()
	store := &fakeSearchQuerier{rows: []dao.SearchHitRow{
		{ID: 2, SourceType: "message", SourceID: "10"},
		{ID: 1, SourceType: "user", SourceID: "7"},
	}}
	svc := NewSearchService(store, NewTextCleaner())

	res, err := svc.UnifiedSearch(context.Background(), SearchParams{
		UserID:          42,
		Query:           "Team",
		Scopes:          []string{"users", "messages"},
		ConversationID:  9,
		CursorCreatedAt: 1000,
		CursorID:        5,
		Limit:           1,
	})
	require.NoError(t, err)
	require.Equal(t, int64(42), store.got.CallerUserID)
	require.Equal(t, "team", store.got.TokenQuery)
	require.Equal(t, []string{"user", "message"}, store.got.SourceTypes)
	require.Equal(t, int64(9), store.got.ConversationID)
	require.Equal(t, int64(1000), store.got.CursorCreatedAt)
	require.Equal(t, int64(5), store.got.CursorID)
	require.Equal(t, 2, store.got.Limit)
	require.Len(t, res.Hits, 1)
	require.True(t, res.HasMore)
	require.Equal(t, int64(2), res.NextCursorID)
}

func TestSearchServiceEmptyTokenQuerySkipsStore(t *testing.T) {
	t.Parallel()
	store := &fakeSearchQuerier{}
	svc := NewSearchService(store, NewTextCleaner())
	res, err := svc.UnifiedSearch(context.Background(), SearchParams{UserID: 1, Query: "..."})
	require.NoError(t, err)
	require.Empty(t, res.Hits)
	require.Zero(t, store.got.Limit)
}

func TestSearchServiceDefaultAndMaxLimit(t *testing.T) {
	t.Parallel()
	store := &fakeSearchQuerier{}
	svc := NewSearchService(store, NewTextCleaner())
	_, err := svc.UnifiedSearch(context.Background(), SearchParams{UserID: 1, Query: "x"})
	require.NoError(t, err)
	require.Equal(t, defaultSearchLimit+1, store.got.Limit)
	_, err = svc.UnifiedSearch(context.Background(), SearchParams{UserID: 1, Query: "x", Limit: 1000})
	require.NoError(t, err)
	require.Equal(t, maxSearchLimit+1, store.got.Limit)
}

func newTestSearchCache(t *testing.T) (*sharedcache.TypedCache[SearchResults], func()) {
	t.Helper()
	mr, err := miniredis.Run()
	require.NoError(t, err)
	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	manager := sharedcache.NewCacheManager(rds, fmt.Sprintf("test:search:invalidate:%d", time.Now().UnixNano()))
	cache := sharedcache.MustTyped[SearchResults](manager, sharedcache.NameSearchResults, time.Minute, time.Minute, 10)
	return cache, func() {
		manager.Close()
		_ = rds.Close()
		mr.Close()
	}
}

func TestSearchServiceCachesReferenceResults(t *testing.T) {
	cache, cleanup := newTestSearchCache(t)
	defer cleanup()
	store := &fakeSearchQuerier{rows: []dao.SearchHitRow{{ID: 2, SourceType: "message", SourceID: "10"}}}
	svc := NewSearchService(store, NewTextCleaner(), WithSearchCache(cache))
	ctx := context.Background()

	params := SearchParams{UserID: 42, Query: "team", Scopes: []string{"messages", "users"}, Limit: 1}
	first, err := svc.UnifiedSearch(ctx, params)
	require.NoError(t, err)
	require.Equal(t, 1, store.calls)

	second, err := svc.UnifiedSearch(ctx, params)
	require.NoError(t, err)
	require.Equal(t, 1, store.calls, "identical query must hit the cache")
	require.Equal(t, first, second)

	_, err = svc.UnifiedSearch(ctx, SearchParams{UserID: 42, Query: " Team ", Scopes: []string{"users", "messages"}, Limit: 1})
	require.NoError(t, err)
	require.Equal(t, 1, store.calls, "scope order and query case must normalize to the same key")

	_, err = svc.UnifiedSearch(ctx, SearchParams{UserID: 43, Query: "team", Scopes: []string{"messages", "users"}, Limit: 1})
	require.NoError(t, err)
	require.Equal(t, 2, store.calls, "callers must never share cached result pages")
}

func TestSearchCacheKeyHashesQueryAndNormalizesScopeOrder(t *testing.T) {
	params := SearchParams{UserID: 42, Query: "Secret Query", ConversationID: 7, CursorCreatedAt: 100, CursorID: 3}
	keyA := searchCacheKey(params, "secret query", []string{"message", "user"}, 20)
	keyB := searchCacheKey(params, "secret query", []string{"user", "message"}, 20)
	require.Equal(t, keyA, keyB)
	require.Contains(t, keyA, "search:results:42:")
	require.NotContains(t, keyA, "secret")
	require.NotContains(t, keyA, "query")

	keyC := searchCacheKey(params, "secret query", []string{"user", "message"}, 10)
	require.NotEqual(t, keyA, keyC)
}
