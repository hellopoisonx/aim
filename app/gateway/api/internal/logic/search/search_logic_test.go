package search

import (
	"context"
	"testing"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	searchservice "github.com/hellopoisonx/aim/app/search/rpc/client/searchservice"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeSearchClient struct {
	searchservice.SearchService

	got  *searchservice.UnifiedSearchReq
	resp *searchservice.UnifiedSearchResp
	err  error
}

func (f *fakeSearchClient) UnifiedSearch(_ context.Context, in *searchservice.UnifiedSearchReq, _ ...grpc.CallOption) (*searchservice.UnifiedSearchResp, error) {
	f.got = in
	return f.resp, f.err
}

var _ searchservice.SearchService = (*fakeSearchClient)(nil)

func TestSearchRequiresIdentity(t *testing.T) {
	t.Parallel()

	client := &fakeSearchClient{}
	_, err := NewSearchLogic(context.Background(), &svc.ServiceContext{SearchClient: client}).
		Search(&types.SearchRequest{Query: "hi"})

	var codeErr *errorx.CodeError
	require.ErrorAs(t, err, &codeErr)
	require.Equal(t, errorx.CodeAuth, codeErr.Code)
	require.Nil(t, client.got)
}

func TestSearchForwardsScopeAndMapsHits(t *testing.T) {
	t.Parallel()

	client := &fakeSearchClient{resp: &searchservice.UnifiedSearchResp{
		Hits: []*searchservice.SearchHit{{
			SourceType:      "message",
			SourceId:        "99",
			ConversationId:  7,
			MessageId:       99,
			SourceCreatedAt: 1700000000000,
			SourceUpdatedAt: 1700000000000,
		}},
		NextCursorCreatedAt: 1700000000000,
		NextCursorId:        50,
		HasMore:             true,
	}}
	logic := NewSearchLogic(authctx.WithIdentity(context.Background(), authctx.Identity{UserID: 42}), &svc.ServiceContext{SearchClient: client})

	resp, err := logic.Search(&types.SearchRequest{
		Query:           "team",
		Scope:           " conversations , messages ",
		ConversationId:  7,
		CursorCreatedAt: 1699999999999,
		CursorId:        50,
		Limit:           20,
	})
	require.NoError(t, err)

	require.Equal(t, int64(42), client.got.GetUserId())
	require.Equal(t, "team", client.got.GetQuery())
	require.Equal(t, []string{"conversations", "messages"}, client.got.GetScopes())
	require.Equal(t, int64(7), client.got.GetConversationId())
	require.Equal(t, int64(1699999999999), client.got.GetCursorCreatedAt())
	require.Equal(t, int64(50), client.got.GetCursorId())
	require.Equal(t, int32(20), client.got.GetLimit())
	require.Equal(t, []types.SearchHitItem{{
		SourceType:      "message",
		SourceId:        "99",
		ConversationId:  7,
		MessageId:       99,
		SourceCreatedAt: 1700000000000,
		SourceUpdatedAt: 1700000000000,
	}}, resp.Hits)
	require.Equal(t, int64(1700000000000), resp.NextCursorCreatedAt)
	require.Equal(t, int64(50), resp.NextCursorId)
	require.True(t, resp.HasMore)
}

func TestSearchWithoutScopeSendsNilScopes(t *testing.T) {
	t.Parallel()

	client := &fakeSearchClient{resp: &searchservice.UnifiedSearchResp{}}
	logic := NewSearchLogic(authctx.WithIdentity(context.Background(), authctx.Identity{UserID: 42}), &svc.ServiceContext{SearchClient: client})

	resp, err := logic.Search(&types.SearchRequest{Query: "team"})
	require.NoError(t, err)
	require.Nil(t, client.got.GetScopes())
	require.Empty(t, resp.Hits)
}

func TestSearchSanitizesUpstreamError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		upstream error
		wantCode int
		wantMsg  string
	}{
		{
			name:     "infrastructure error is hidden",
			upstream: status.Error(codes.Unavailable, "search password=leaked"),
			wantCode: errorx.CodeInternal,
			wantMsg:  "internal error",
		},
		{
			name:     "client-visible grpc error keeps its message",
			upstream: status.Error(codes.InvalidArgument, "query too long"),
			wantCode: errorx.CodeBadInput,
			wantMsg:  "query too long",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			client := &fakeSearchClient{err: tt.upstream}
			logic := NewSearchLogic(authctx.WithIdentity(context.Background(), authctx.Identity{UserID: 42}), &svc.ServiceContext{SearchClient: client})
			_, err := logic.Search(&types.SearchRequest{Query: "team"})

			var codeErr *errorx.CodeError
			require.ErrorAs(t, err, &codeErr)
			require.Equal(t, tt.wantCode, codeErr.Code)
			require.Equal(t, tt.wantMsg, codeErr.Message)
		})
	}
}

func TestMapSearchHitsNilInputYieldsEmptySlice(t *testing.T) {
	t.Parallel()
	require.Equal(t, []types.SearchHitItem{}, mapSearchHits(nil))
}
