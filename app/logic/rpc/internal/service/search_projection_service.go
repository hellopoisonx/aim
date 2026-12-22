package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedattachment "github.com/hellopoisonx/aim/app/shared/attachment"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/events"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"
)

// SearchProjection is the authoritative, transient view the search domain
// indexes. TextFields never leave this service except through the RPC response
// and are never persisted by logic or search.
type SearchProjection struct {
	SourceType      string
	SourceID        string
	UserID          int64
	FriendID        int64
	ConversationID  int64
	MessageID       int64
	VisibleUserIDs  []int64
	IsPublic        bool
	TextFields      []string
	ContentType     string
	SourceCreatedAt int64
	SourceUpdatedAt int64
	LastEventID     int64
	Deleted         bool
}

var ErrSearchProjectionNotFound = errorx.NewCodeError(errorx.CodeNotFound, "search projection not found")

const (
	defaultSearchProjectionLimit = 200
	maxSearchProjectionLimit     = 1000
)

const searchContentTypeText = "text"

// SearchProjectionStore is the read-only DAO slice needed by projections.
type SearchProjectionStore interface {
	GetUserInfoByID(ctx context.Context, id int64) (orm.UserInfo, error)
	GetFriendshipByPair(ctx context.Context, userID, friendID int64) (orm.Friendship, error)
	ListFriendTagsForFriend(ctx context.Context, userID, friendID int64) ([]orm.FriendTag, error)
	GetConversation(ctx context.Context, id int64) (orm.Conversation, error)
	GetConversationMembers(ctx context.Context, conversationID int64) ([]orm.ConversationMember, error)
	GetMessageByID(ctx context.Context, id int64) (orm.Message, error)
	ListSearchProjectionUsers(ctx context.Context, afterSourceID string, limit int) ([]orm.UserInfo, error)
	ListSearchProjectionFriendships(ctx context.Context, afterSourceID string, limit int) ([]dao.SearchProjectionFriendRow, error)
	ListSearchProjectionFriendApplications(ctx context.Context, afterSourceID string, limit int) ([]dao.SearchProjectionFriendApplicationRow, error)
	ListSearchProjectionConversations(ctx context.Context, afterSourceID string, limit int) ([]dao.SearchProjectionConversationRow, error)
	ListSearchProjectionMessages(ctx context.Context, afterSourceID string, limit int) ([]dao.SearchProjectionMessageRow, error)
}

type SearchProjectionService struct {
	store SearchProjectionStore
}

func NewSearchProjectionService(store SearchProjectionStore) *SearchProjectionService {
	return &SearchProjectionService{store: store}
}

func unixMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func parsePairSourceID(sourceID string) (int64, int64, error) {
	parts := strings.Split(sourceID, ":")
	if len(parts) != 2 {
		return 0, 0, errorx.NewCodeError(errorx.CodeBadInput, "invalid pair source_id")
	}
	a, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || a <= 0 {
		return 0, 0, errorx.NewCodeError(errorx.CodeBadInput, "invalid pair source_id")
	}
	b, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || b <= 0 {
		return 0, 0, errorx.NewCodeError(errorx.CodeBadInput, "invalid pair source_id")
	}
	return a, b, nil
}

func parseNumericSourceID(sourceID string) (int64, error) {
	id, err := strconv.ParseInt(sourceID, 10, 64)
	if err != nil || id <= 0 {
		return 0, errorx.NewCodeError(errorx.CodeBadInput, "invalid numeric source_id")
	}
	return id, nil
}

func uniquePositiveIDs(ids ...int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func projectUser(info orm.UserInfo) SearchProjection {
	return SearchProjection{
		SourceType:      events.SearchSourceUser,
		SourceID:        strconv.FormatInt(info.ID, 10),
		UserID:          info.ID,
		IsPublic:        true,
		TextFields:      []string{info.Nickname, info.Email},
		ContentType:     searchContentTypeText,
		SourceCreatedAt: unixMilli(info.CreatedAt),
		SourceUpdatedAt: unixMilli(info.UpdatedAt),
		Deleted:         info.Status != shareduser.StatusEnabled,
	}
}

func projectFriend(row dao.SearchProjectionFriendRow) SearchProjection {
	var text []string
	if strings.TrimSpace(row.Tags) != "" {
		text = []string{row.Tags}
	}
	return SearchProjection{
		SourceType:      events.SearchSourceFriend,
		SourceID:        strconv.FormatInt(row.OwnerID, 10) + ":" + strconv.FormatInt(row.PeerID, 10),
		UserID:          row.OwnerID,
		FriendID:        row.PeerID,
		VisibleUserIDs:  []int64{row.OwnerID},
		TextFields:      text,
		ContentType:     "tags",
		SourceCreatedAt: unixMilli(row.CreatedAt),
		SourceUpdatedAt: unixMilli(row.UpdatedAt),
		Deleted:         row.Status != FriendshipStatusAccepted,
	}
}

func projectFriendApplication(row dao.SearchProjectionFriendApplicationRow) SearchProjection {
	return SearchProjection{
		SourceType:      events.SearchSourceFriendApplication,
		SourceID:        strconv.FormatInt(row.RequesterID, 10) + ":" + strconv.FormatInt(row.RecipientID, 10),
		UserID:          row.RequesterID,
		FriendID:        row.RecipientID,
		VisibleUserIDs:  uniquePositiveIDs(row.RequesterID, row.RecipientID),
		ContentType:     "relation",
		SourceCreatedAt: unixMilli(row.CreatedAt),
		SourceUpdatedAt: unixMilli(row.UpdatedAt),
	}
}

func projectConversation(row dao.SearchProjectionConversationRow) SearchProjection {
	var text []string
	if strings.TrimSpace(row.Name) != "" {
		text = []string{row.Name}
	}
	return SearchProjection{
		SourceType:      events.SearchSourceConversation,
		SourceID:        strconv.FormatInt(row.ID, 10),
		ConversationID:  row.ID,
		VisibleUserIDs:  []int64(row.MemberIDs),
		TextFields:      text,
		ContentType:     searchContentTypeText,
		SourceCreatedAt: unixMilli(row.CreatedAt),
		SourceUpdatedAt: unixMilli(row.CreatedAt),
		Deleted:         !row.IsActive,
	}
}

func messageContentType(messageType string) string {
	switch {
	case messageType == "system":
		return "system"
	case sharedattachment.IsAttachmentMessageType(messageType):
		return "attachment"
	default:
		return searchContentTypeText
	}
}

func projectMessage(row dao.SearchProjectionMessageRow) SearchProjection {
	return SearchProjection{
		SourceType:      events.SearchSourceMessage,
		SourceID:        strconv.FormatInt(row.ID, 10),
		ConversationID:  row.ConversationID,
		MessageID:       row.ID,
		VisibleUserIDs:  []int64(row.MemberIDs),
		TextFields:      []string{string(row.Content)},
		ContentType:     messageContentType(row.MessageType),
		SourceCreatedAt: unixMilli(row.CreatedAt),
		SourceUpdatedAt: unixMilli(row.CreatedAt),
		LastEventID:     row.ID,
	}
}

func (s *SearchProjectionService) Get(ctx context.Context, sourceType, sourceID string) (SearchProjection, error) {
	if s == nil || s.store == nil {
		return SearchProjection{}, errorx.NewCodeError(errorx.CodeInternal, "search projection service not configured")
	}
	switch sourceType {
	case events.SearchSourceUser:
		id, err := parseNumericSourceID(sourceID)
		if err != nil {
			return SearchProjection{}, err
		}
		info, err := s.store.GetUserInfoByID(ctx, id)
		if err != nil {
			if errors.Is(err, dao.ErrNotFound) {
				return SearchProjection{}, ErrSearchProjectionNotFound
			}
			return SearchProjection{}, err
		}
		return projectUser(info), nil

	case events.SearchSourceFriend:
		ownerID, peerID, err := parsePairSourceID(sourceID)
		if err != nil {
			return SearchProjection{}, err
		}
		friendship, err := s.store.GetFriendshipByPair(ctx, ownerID, peerID)
		if err != nil {
			if errors.Is(err, dao.ErrNotFound) {
				return SearchProjection{}, ErrSearchProjectionNotFound
			}
			return SearchProjection{}, err
		}
		tags, err := s.store.ListFriendTagsForFriend(ctx, ownerID, peerID)
		if err != nil {
			return SearchProjection{}, err
		}
		names := make([]string, 0, len(tags))
		for _, tag := range tags {
			names = append(names, tag.Name)
		}
		return projectFriend(dao.SearchProjectionFriendRow{
			OwnerID: ownerID, PeerID: peerID, Status: friendship.Status,
			CreatedAt: friendship.CreatedAt, UpdatedAt: friendship.UpdatedAt,
			Tags: strings.Join(names, " "),
		}), nil

	case events.SearchSourceConversation:
		id, err := parseNumericSourceID(sourceID)
		if err != nil {
			return SearchProjection{}, err
		}
		conv, err := s.store.GetConversation(ctx, id)
		if err != nil {
			if errors.Is(err, dao.ErrNotFound) {
				return SearchProjection{}, ErrSearchProjectionNotFound
			}
			return SearchProjection{}, err
		}
		members, err := s.store.GetConversationMembers(ctx, id)
		if err != nil {
			return SearchProjection{}, err
		}
		return projectConversation(dao.SearchProjectionConversationRow{
			ID: conv.ID, LastSeq: conv.LastSeq, ConversationType: string(conv.ConversationType),
			IsActive: conv.IsActive, Name: conv.Name, Avatar: conv.Avatar, CreatorID: conv.CreatorID,
			CreatedAt: conv.CreatedAt, MemberIDs: memberIDs(members),
		}), nil

	case events.SearchSourceMessage:
		id, err := parseNumericSourceID(sourceID)
		if err != nil {
			return SearchProjection{}, err
		}
		msg, err := s.store.GetMessageByID(ctx, id)
		if err != nil {
			if errors.Is(err, dao.ErrNotFound) {
				return SearchProjection{}, ErrSearchProjectionNotFound
			}
			return SearchProjection{}, err
		}
		members, err := s.store.GetConversationMembers(ctx, msg.ConversationID)
		if err != nil {
			return SearchProjection{}, err
		}
		return projectMessage(dao.SearchProjectionMessageRow{
			ID: msg.ID, Seq: msg.Seq, ConversationID: msg.ConversationID, SenderID: msg.SenderID,
			MessageType: msg.MessageType, Content: msg.Content, ClientMsgID: msg.ClientMsgID,
			Mentions: msg.Mentions, CreatedAt: msg.CreatedAt, MemberIDs: memberIDs(members),
		}), nil

	case events.SearchSourceFriendApplication:
		requesterID, recipientID, err := parsePairSourceID(sourceID)
		if err != nil {
			return SearchProjection{}, err
		}
		friendship, err := s.store.GetFriendshipByPair(ctx, requesterID, recipientID)
		if err != nil {
			if errors.Is(err, dao.ErrNotFound) {
				return SearchProjection{}, ErrSearchProjectionNotFound
			}
			return SearchProjection{}, err
		}
		return projectFriendApplication(dao.SearchProjectionFriendApplicationRow{
			RequesterID: requesterID, RecipientID: recipientID, Status: friendship.Status,
			CreatedAt: friendship.CreatedAt, UpdatedAt: friendship.UpdatedAt,
		}), nil

	default:
		return SearchProjection{}, errorx.NewCodeError(errorx.CodeBadInput, "unknown search source_type")
	}
}

func memberIDs(members []orm.ConversationMember) []int64 {
	ids := make([]int64, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	return ids
}

func normalizeProjectionLimit(limit int32) int {
	if limit <= 0 {
		return defaultSearchProjectionLimit
	}
	if limit > maxSearchProjectionLimit {
		return maxSearchProjectionLimit
	}
	return int(limit)
}

// List returns the next batch of authoritative projections for backfill.
func (s *SearchProjectionService) List(ctx context.Context, sourceType, cursor string, limit int32) ([]SearchProjection, string, bool, error) {
	if s == nil || s.store == nil {
		return nil, "", false, errorx.NewCodeError(errorx.CodeInternal, "search projection service not configured")
	}
	fetch := normalizeProjectionLimit(limit) + 1
	var (
		out []SearchProjection
		err error
	)
	switch sourceType {
	case events.SearchSourceUser:
		var rows []orm.UserInfo
		rows, err = s.store.ListSearchProjectionUsers(ctx, cursor, fetch)
		if err == nil {
			for _, row := range rows {
				out = append(out, projectUser(row))
			}
		}
	case events.SearchSourceFriend:
		var rows []dao.SearchProjectionFriendRow
		rows, err = s.store.ListSearchProjectionFriendships(ctx, cursor, fetch)
		if err == nil {
			for _, row := range rows {
				out = append(out, projectFriend(row))
			}
		}
	case events.SearchSourceConversation:
		var rows []dao.SearchProjectionConversationRow
		rows, err = s.store.ListSearchProjectionConversations(ctx, cursor, fetch)
		if err == nil {
			for _, row := range rows {
				out = append(out, projectConversation(row))
			}
		}
	case events.SearchSourceMessage:
		var rows []dao.SearchProjectionMessageRow
		rows, err = s.store.ListSearchProjectionMessages(ctx, cursor, fetch)
		if err == nil {
			for _, row := range rows {
				out = append(out, projectMessage(row))
			}
		}
	case events.SearchSourceFriendApplication:
		var rows []dao.SearchProjectionFriendApplicationRow
		rows, err = s.store.ListSearchProjectionFriendApplications(ctx, cursor, fetch)
		if err == nil {
			for _, row := range rows {
				out = append(out, projectFriendApplication(row))
			}
		}
	default:
		return nil, "", false, errorx.NewCodeError(errorx.CodeBadInput, "unknown search source_type")
	}
	if err != nil {
		return nil, "", false, err
	}

	pageSize := fetch - 1
	hasMore := len(out) > pageSize
	if hasMore {
		out = out[:pageSize]
	}
	nextCursor := cursor
	if len(out) > 0 {
		nextCursor = out[len(out)-1].SourceID
	}
	return out, nextCursor, hasMore, nil
}
