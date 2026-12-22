package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	searchdao "github.com/hellopoisonx/aim/app/search/rpc/model/dao"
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
	SourceType      string
	SourceID        string
	UserID          int64
	FriendID        int64
	ConversationID  int64
	MessageID       int64
	SourceCreatedAt int64
	SourceUpdatedAt int64
}

// SearchResults is one page of reference-only hits.
type SearchResults struct {
	Hits                []SearchHit
	NextCursorCreatedAt int64
	NextCursorID        int64
	HasMore             bool
}

// SearchService implements UnifiedSearch against search_documents.
type SearchService struct {
	store   SearchQuerier
	cleaner *TextCleaner
}

func NewSearchService(store SearchQuerier, cleaner *TextCleaner) *SearchService {
	if cleaner == nil {
		cleaner = NewTextCleaner()
	}
	return &SearchService{store: store, cleaner: cleaner}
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
	rows, err := s.store.Search(ctx, searchdao.SearchQuery{
		CallerUserID:    params.UserID,
		TokenQuery:      tokenQuery,
		SourceTypes:     sourceTypes,
		ConversationID:  params.ConversationID,
		CursorCreatedAt: params.CursorCreatedAt,
		CursorID:        params.CursorID,
		Limit:           limit + 1,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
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
