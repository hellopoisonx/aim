package service

import (
	"context"
	"errors"
	"strings"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/events"
)

const (
	CodeTagNotFound    = 40420
	CodeTagNameEmpty   = 40020
	CodeTagNameTooLong = 40021
	CodeNotFriend      = 40321
)

const friendTagNameMaxLen = 64

var (
	ErrTagNotFound    = errorx.NewCodeError(CodeTagNotFound, "tag not found")
	ErrTagNameEmpty   = errorx.NewCodeError(CodeTagNameEmpty, "tag name must not be empty after trimming")
	ErrTagNameTooLong = errorx.NewCodeError(CodeTagNameTooLong, "tag name exceeds maximum length")
	ErrNotFriend      = errorx.NewCodeError(CodeNotFriend, "not an accepted friend")
)

// FriendTagStore defines the DAO methods required by the friend tag service.
type FriendTagStore interface {
	CreateFriendTag(ctx context.Context, id, userID int64, name string) (orm.FriendTag, error)
	GetFriendTagByID(ctx context.Context, userID, tagID int64) (orm.FriendTag, error)
	GetFriendTagsByIDs(ctx context.Context, userID int64, ids []int64) ([]orm.FriendTag, error)
	RenameFriendTag(ctx context.Context, userID, tagID int64, name string) (orm.FriendTag, error)
	DeleteFriendTag(ctx context.Context, userID, tagID int64) (int64, error)
	ReplaceFriendTags(ctx context.Context, userID, friendID int64, tagIDs []int64) error
	RemoveFriendTagAssignment(ctx context.Context, userID, friendID, tagID int64) (int64, error)
	ListFriendTagsForFriend(ctx context.Context, userID, friendID int64) ([]orm.FriendTag, error)
	ListFriendsByTagID(ctx context.Context, userID, tagID int64) ([]orm.Friendship, error)
	ListFriendsByTagName(ctx context.Context, userID int64, name string) ([]orm.Friendship, error)
	ListFriends(ctx context.Context, userID int64) ([]orm.Friendship, error)
	GetFriendshipByPair(ctx context.Context, userID, friendID int64) (orm.Friendship, error)
	ListFriendTags(ctx context.Context, userID int64) ([]orm.FriendTag, error)
	GetFriendshipBidirectional(ctx context.Context, userID, friendID int64) ([]orm.Friendship, error)
	ListFriendIDsByTag(ctx context.Context, userID, tagID int64) ([]int64, error)
}

// FriendTagSearchTxRunner runs a tag mutation and its search source events in
// one database transaction.
type FriendTagSearchTxRunner interface {
	WithFriendTagSearchTx(ctx context.Context, evts []events.SearchSourceChangedEvent, fn func(FriendTagStore) error) error
}

// FriendshipTagService provides friend tag operations.
type FriendshipTagService struct {
	store    FriendTagStore
	idGen    IDGenerator
	searchTx FriendTagSearchTxRunner
}

// IDGenerator generates unique IDs (Snowflake).
type IDGenerator interface {
	NextID() (int64, error)
}

type FriendshipTagServiceOption func(*FriendshipTagService)

func WithFriendTagSearchTxRunner(runner FriendTagSearchTxRunner) FriendshipTagServiceOption {
	return func(s *FriendshipTagService) {
		s.searchTx = runner
	}
}

// NewFriendshipTagService creates a new FriendshipTagService.
func NewFriendshipTagService(store FriendTagStore, idGen IDGenerator, opts ...FriendshipTagServiceOption) *FriendshipTagService {
	svc := &FriendshipTagService{store: store, idGen: idGen}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	return svc
}

func (s *FriendshipTagService) runTagTx(ctx context.Context, evts []events.SearchSourceChangedEvent, fn func(FriendTagStore) error) error {
	if s.searchTx == nil || len(evts) == 0 {
		return fn(s.store)
	}
	return s.searchTx.WithFriendTagSearchTx(ctx, evts, fn)
}

func (s *FriendshipTagService) friendEvents(userID int64, friendIDs []int64) []events.SearchSourceChangedEvent {
	evts := make([]events.SearchSourceChangedEvent, 0, len(friendIDs))
	for _, friendID := range friendIDs {
		evts = append(evts, newSearchSourceEvent(
			s.idGen, events.SearchSourceFriend, pairSourceID(userID, friendID), events.SearchOpUpsert, 0,
		))
	}
	return evts
}

// CreateTag creates a new friend tag for the user.
func (s *FriendshipTagService) CreateTag(ctx context.Context, userID int64, name string) (orm.FriendTag, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return orm.FriendTag{}, ErrTagNameEmpty
	}
	if len(name) > friendTagNameMaxLen {
		return orm.FriendTag{}, ErrTagNameTooLong
	}

	id, err := s.idGen.NextID()
	if err != nil {
		return orm.FriendTag{}, err
	}
	return s.store.CreateFriendTag(ctx, id, userID, name)
}

// RenameTag renames an existing tag.
func (s *FriendshipTagService) RenameTag(ctx context.Context, userID, tagID int64, name string) (orm.FriendTag, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return orm.FriendTag{}, ErrTagNameEmpty
	}
	if len(name) > friendTagNameMaxLen {
		return orm.FriendTag{}, ErrTagNameTooLong
	}

	_, err := s.store.GetFriendTagByID(ctx, userID, tagID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return orm.FriendTag{}, ErrTagNotFound
		}
		return orm.FriendTag{}, err
	}

	friendIDs, err := s.store.ListFriendIDsByTag(ctx, userID, tagID)
	if err != nil {
		return orm.FriendTag{}, err
	}
	var renamed orm.FriendTag
	err = s.runTagTx(ctx, s.friendEvents(userID, friendIDs), func(store FriendTagStore) error {
		var renameErr error
		renamed, renameErr = store.RenameFriendTag(ctx, userID, tagID, name)
		return renameErr
	})
	if err != nil {
		return orm.FriendTag{}, err
	}
	return renamed, nil
}

// DeleteTag deletes a tag and cascade-deletes all assignments.
func (s *FriendshipTagService) DeleteTag(ctx context.Context, userID, tagID int64) (bool, error) {
	friendIDs, err := s.store.ListFriendIDsByTag(ctx, userID, tagID)
	if err != nil {
		return false, err
	}
	var rows int64
	err = s.runTagTx(ctx, s.friendEvents(userID, friendIDs), func(store FriendTagStore) error {
		var deleteErr error
		rows, deleteErr = store.DeleteFriendTag(ctx, userID, tagID)
		return deleteErr
	})
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

// ListTags returns all tags created by the user.
func (s *FriendshipTagService) ListTags(ctx context.Context, userID int64) ([]orm.FriendTag, error) {
	return s.store.ListFriendTags(ctx, userID)
}

// ensureAcceptedFriend verifies the user and target are accepted friends.
func (s *FriendshipTagService) ensureAcceptedFriend(ctx context.Context, userID, friendID int64) error {
	rows, err := s.store.GetFriendshipBidirectional(ctx, userID, friendID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Status == FriendshipStatusAccepted {
			return nil
		}
	}
	return ErrNotFriend
}

// SetTags sets the tags for a friend (full replacement).
func (s *FriendshipTagService) SetTags(ctx context.Context, userID, friendID int64, tagIDs []int64) error {
	if err := s.ensureAcceptedFriend(ctx, userID, friendID); err != nil {
		return err
	}
	if len(tagIDs) > 0 {
		if _, err := s.store.GetFriendTagsByIDs(ctx, userID, tagIDs); err != nil {
			return err
		}
	}
	return s.runTagTx(ctx, s.friendEvents(userID, []int64{friendID}), func(store FriendTagStore) error {
		return store.ReplaceFriendTags(ctx, userID, friendID, tagIDs)
	})
}

// UntagFriend detaches one tag from one friend, leaving the tag and every
// other friend's assignment intact.
func (s *FriendshipTagService) UntagFriend(ctx context.Context, userID, friendID, tagID int64) (bool, error) {
	if err := s.ensureAcceptedFriend(ctx, userID, friendID); err != nil {
		return false, err
	}
	var rows int64
	err := s.runTagTx(ctx, s.friendEvents(userID, []int64{friendID}), func(store FriendTagStore) error {
		var removeErr error
		rows, removeErr = store.RemoveFriendTagAssignment(ctx, userID, friendID, tagID)
		return removeErr
	})
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

// GetFriendTags returns the tags assigned to a specific friend.
func (s *FriendshipTagService) GetFriendTags(ctx context.Context, userID, friendID int64) ([]orm.FriendTag, error) {
	return s.store.ListFriendTagsForFriend(ctx, userID, friendID)
}
