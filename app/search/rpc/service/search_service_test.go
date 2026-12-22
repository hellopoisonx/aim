package service

import (
	"context"
	"testing"

	"github.com/hellopoisonx/aim/app/search/rpc/model/dao"
	"github.com/stretchr/testify/require"
)

type fakeSearchQuerier struct {
	got  dao.SearchQuery
	rows []dao.SearchHitRow
	err  error
}

func (f *fakeSearchQuerier) Search(_ context.Context, q dao.SearchQuery) ([]dao.SearchHitRow, error) {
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
