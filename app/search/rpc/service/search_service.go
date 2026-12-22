package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	searchdao "github.com/hellopoisonx/aim/app/search/rpc/model/dao"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/events"
)

const (
	CodeSearchQueryEmpty = 40030

	defaultSearchLimit = 20
	maxSearchLimit     = 100
)

var ErrSearchQueryEmpty = errorx.NewCodeError(CodeSearchQueryEmpty, "search query must not be empty")

// ScopeFromAPI maps the public plural scope vocabulary to the internal singular
// source type. Empty input means all scopes.
var ScopeFromAPI = map[string]string{
	"users":               events.SearchSourceUser,
	"friends":             events.SearchSourceFriend,
	"conversations":       events.SearchSourceConversation,
	"messages":            events.SearchSourceMessage,
	"friend_applications": events.SearchSourceFriendApplication,
}

// SearchQuerier is the DAO slice needed by SearchService.
type SearchQuerier interface {
	Search(ctx context.Context, q searchdao.SearchQuery) ([]searchdao.SearchHitRow, error)
}

// SearchParams carries one UnifiedSearch request.
type SearchParams struct {
	UserID          int64
	Query           string
	Scopes          []string
	ConversationID  int64
	CursorCreatedAt int64
	CursorID        int64
	Limit           int32
}

// SearchHit is one reference-only hit.
type SearchHit struct {
	SourceType      string `json:"source_type"`
	SourceID        string `json:"source_id"`
	UserID          int64  `json:"user_id,omitempty"`
	FriendID        int64  `json:"friend_id,omitempty"`
	ConversationID  int64  `json:"conversation_id,omitempty"`
	MessageID       int64  `json:"message_id,omitempty"`
	SourceCreatedAt int64  `json:"source_created_at"`
	SourceUpdatedAt int64  `json:"source_updated_at"`
}

// SearchResults is one page of reference-only hits.
type SearchResults struct {
	Hits                []SearchHit `json:"hits"`
	NextCursorCreatedAt int64       `json:"next_cursor_created_at,omitempty"`
	NextCursorID        int64       `json:"next_cursor_id,omitempty"`
	HasMore             bool        `json:"has_more,omitempty"`
}

// SearchService implements UnifiedSearch against search_documents.
type SearchService struct {
	store   SearchQuerier
	cleaner *TextCleaner
	cache   *sharedcache.TypedCache[SearchResults]
}

type SearchServiceOption func(*SearchService)

// WithSearchCache installs the shared two-level cache for reference-only
// result pages. Cache keys carry only a hashed query fingerprint.
func WithSearchCache(cache *sharedcache.TypedCache[SearchResults]) SearchServiceOption {
	return func(s *SearchService) {
		s.cache = cache
	}
}

func NewSearchService(store SearchQuerier, cleaner *TextCleaner, opts ...SearchServiceOption) *SearchService {
	if cleaner == nil {
		cleaner = NewTextCleaner()
	}
	svc := &SearchService{store: store, cleaner: cleaner}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	return svc
}

func ParseScopes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{events.SearchSourceUser, events.SearchSourceFriend, events.SearchSourceConversation, events.SearchSourceMessage, events.SearchSourceFriendApplication}, nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		scope := strings.ToLower(strings.TrimSpace(item))
		if scope == "" {
			continue
		}
		sourceType, ok := ScopeFromAPI[scope]
		if !ok {
			return nil, errorx.NewCodeError(errorx.CodeBadInput, fmt.Sprintf("unknown search scope %q", item))
		}
		if !slices.Contains(out, sourceType) {
			out = append(out, sourceType)
		}
	}
	if len(out) == 0 {
		return []string{events.SearchSourceUser, events.SearchSourceFriend, events.SearchSourceConversation, events.SearchSourceMessage, events.SearchSourceFriendApplication}, nil
	}
	return out, nil
}

func normalizeSearchLimit(limit int32) int {
	if limit <= 0 {
		return defaultSearchLimit
	}
	if limit > maxSearchLimit {
		return maxSearchLimit
	}
	return int(limit)
}

type searchCacheFingerprint struct {
	UserID          int64    `json:"user_id"`
	TokenQuery      string   `json:"token_query"`
	SourceTypes     []string `json:"source_types"`
	ConversationID  int64    `json:"conversation_id"`
	CursorCreatedAt int64    `json:"cursor_created_at"`
	CursorID        int64    `json:"cursor_id"`
	Limit           int      `json:"limit"`
}

// searchCacheKey hashes the normalized query so tokens and raw search text
// never appear in Redis keys or cache logs.
func searchCacheKey(params SearchParams, tokenQuery string, sourceTypes []string, limit int) string {
	types := slices.Clone(sourceTypes)
	slices.Sort(types)
	raw, err := json.Marshal(searchCacheFingerprint{
		UserID:          params.UserID,
		TokenQuery:      tokenQuery,
		SourceTypes:     types,
		ConversationID:  params.ConversationID,
		CursorCreatedAt: params.CursorCreatedAt,
		CursorID:        params.CursorID,
		Limit:           limit,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return sharedcache.SearchResultsKey(params.UserID, hex.EncodeToString(sum[:]))
}

func (s *SearchService) UnifiedSearch(ctx context.Context, params SearchParams) (*SearchResults, error) {
	if params.UserID <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "user_id is required and must be positive")
	}
	if strings.TrimSpace(params.Query) == "" {
		return nil, ErrSearchQueryEmpty
	}
	sourceTypes, err := ParseScopes(params.Scopes)
	if err != nil {
		return nil, err
	}
	tokenQuery := s.cleaner.QueryTokens(params.Query)
	if tokenQuery == "" {
		return &SearchResults{Hits: []SearchHit{}}, nil
	}
	limit := normalizeSearchLimit(params.Limit)
	query := searchdao.SearchQuery{
		CallerUserID:    params.UserID,
		TokenQuery:      tokenQuery,
		SourceTypes:     sourceTypes,
		ConversationID:  params.ConversationID,
		CursorCreatedAt: params.CursorCreatedAt,
		CursorID:        params.CursorID,
		Limit:           limit + 1,
	}
	if s.cache == nil {
		return s.search(ctx, query, limit)
	}
	key := searchCacheKey(params, tokenQuery, sourceTypes, limit)
	if key == "" {
		return s.search(ctx, query, limit)
	}
	results, err := s.cache.Take(ctx, key, func() (SearchResults, error) {
		res, searchErr := s.search(ctx, query, limit)
		if searchErr != nil {
			return SearchResults{}, searchErr
		}
		return *res, nil
	})
	if err != nil {
		return nil, err
	}
	return &results, nil
}

func (s *SearchService) search(ctx context.Context, query searchdao.SearchQuery, limit int) (*SearchResults, error) {
	rows, err := s.store.Search(ctx, query)
	if err != nil {
		return nil, err
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	hits := make([]SearchHit, 0, len(rows))
	for _, row := range rows {
		hits = append(hits, SearchHit{
			SourceType:      row.SourceType,
			SourceID:        row.SourceID,
			UserID:          row.UserID,
			FriendID:        row.FriendID,
			ConversationID:  row.ConversationID,
			MessageID:       row.MessageID,
			SourceCreatedAt: row.SourceCreatedAt.UnixMilli(),
			SourceUpdatedAt: row.SourceUpdatedAt.UnixMilli(),
		})
	}
	results := &SearchResults{Hits: hits, HasMore: hasMore}
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		results.NextCursorCreatedAt = last.SourceCreatedAt.UnixMilli()
		results.NextCursorID = last.ID
	}
	return results, nil
}
