package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/servicefakes"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/stretchr/testify/require"
)

func TestBuildSearchEventMessagesCarriesOnlyReferences(t *testing.T) {
	t.Parallel()
	msgs, err := BuildSearchEventMessages(context.Background(), "aim-search-source-events", []events.SearchSourceChangedEvent{{
		EventID: 123, Op: events.SearchOpUpsert, SourceType: "user", SourceID: "7", OccurredAt: 999,
	}})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Equal(t, "search.source:123", msgs[0].EventUID)
	require.Equal(t, "7", msgs[0].Key)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(msgs[0].Body, &decoded))
	require.NotContains(t, decoded, "text")
	require.NotContains(t, decoded, "content")
	require.Equal(t, "user", decoded["source_type"])
}

func TestBuildSearchEventMessagesValidatesInput(t *testing.T) {
	t.Parallel()
	_, err := BuildSearchEventMessages(context.Background(), "", nil)
	require.Error(t, err)
	_, err = BuildSearchEventMessages(context.Background(), "topic", []events.SearchSourceChangedEvent{{SourceID: "1"}})
	require.Error(t, err)
}

type userInfoRunnerAdapter struct {
	store UserInfoStore
	evts  []events.SearchSourceChangedEvent
	ran   bool
}

func (r *userInfoRunnerAdapter) WithUserInfoSearchTx(_ context.Context, evts []events.SearchSourceChangedEvent, fn func(UserInfoStore) error) error {
	r.evts = append(r.evts, evts...)
	r.ran = true
	return fn(r.store)
}

func TestUserInfoServiceEmitsSearchSourceEventInTransaction(t *testing.T) {
	t.Parallel()
	store := &fakeUserInfoQuerier{users: map[int64]orm.UserInfo{
		7: {ID: 7, Email: "a@example.com", Nickname: "old", Status: 1},
	}}
	runner := &userInfoRunnerAdapter{store: store}
	svc := NewUserInfoService(store, WithUserInfoSearchTxRunner(runner), WithUserInfoIDGenerator(fixedIDGen{id: 321}))

	_, err := svc.UpdateUserInfoProfile(context.Background(), 7, "new", "")
	require.NoError(t, err)
	require.True(t, runner.ran)
	require.Len(t, runner.evts, 1)
	require.Equal(t, events.SearchSourceUser, runner.evts[0].SourceType)
	require.Equal(t, "7", runner.evts[0].SourceID)
	require.Equal(t, events.SearchOpUpsert, runner.evts[0].Op)
	require.Equal(t, int64(321), runner.evts[0].EventID)
}

type recordingFriendshipTxRunner struct {
	evts  []events.SearchSourceChangedEvent
	store FriendshipStore
}

func (r *recordingFriendshipTxRunner) WithFriendshipSearchTx(_ context.Context, evts []events.SearchSourceChangedEvent, fn func(FriendshipStore) error) error {
	r.evts = append(r.evts, evts...)
	return fn(r.store)
}

func TestFriendshipServiceAcceptEmitsFriendAndApplicationEvents(t *testing.T) {
	t.Parallel()
	store := &fakeFriendshipStore{direct: orm.Friendship{UserID: 2, FriendID: 1, Status: FriendshipStatusPending}}
	runner := &recordingFriendshipTxRunner{store: store}
	svc := NewFriendshipService(store, WithFriendshipSearchTxRunner(runner), WithFriendshipIDGenerator(fixedIDGen{id: 99}))

	_, err := svc.AcceptFriend(context.Background(), 2, 1)
	require.NoError(t, err)
	require.Len(t, runner.evts, 3)
	types := []string{runner.evts[0].SourceType, runner.evts[1].SourceType, runner.evts[2].SourceType}
	require.Contains(t, types, events.SearchSourceFriendApplication)
	ids := []string{runner.evts[0].SourceID, runner.evts[1].SourceID, runner.evts[2].SourceID}
	require.Contains(t, ids, "2:1")
	require.Contains(t, ids, "1:2")
	for _, evt := range runner.evts {
		require.Equal(t, events.SearchOpUpsert, evt.Op)
	}
}

type recordingTagTxRunner struct {
	evts  []events.SearchSourceChangedEvent
	store FriendTagStore
}

func (r *recordingTagTxRunner) WithFriendTagSearchTx(_ context.Context, evts []events.SearchSourceChangedEvent, fn func(FriendTagStore) error) error {
	r.evts = append(r.evts, evts...)
	return fn(r.store)
}

func TestFriendshipTagServiceSetTagsEmitsFriendEvent(t *testing.T) {
	t.Parallel()
	store := &fakeTagStore{friendships: []orm.Friendship{{UserID: 1, FriendID: 2, Status: FriendshipStatusAccepted}}}
	runner := &recordingTagTxRunner{store: store}
	svc := NewFriendshipTagService(store, fixedIDGen{id: 3}, WithFriendTagSearchTxRunner(runner))

	require.NoError(t, svc.SetTags(context.Background(), 1, 2, []int64{3}))
	require.Len(t, runner.evts, 1)
	require.Equal(t, events.SearchSourceFriend, runner.evts[0].SourceType)
	require.Equal(t, "1:2", runner.evts[0].SourceID)
	require.Equal(t, events.SearchOpUpsert, runner.evts[0].Op)
}

type rejectingEmptyTagTxRunner struct{ store FriendTagStore }

func (r *rejectingEmptyTagTxRunner) WithFriendTagSearchTx(_ context.Context, evts []events.SearchSourceChangedEvent, fn func(FriendTagStore) error) error {
	if len(evts) == 0 {
		return errors.New("rocketmq: transactional publish requires at least one message")
	}
	return fn(r.store)
}

func TestFriendshipTagServiceEmptyEventsSkipSearchTx(t *testing.T) {
	t.Parallel()
	store := &fakeTagStore{}
	svc := NewFriendshipTagService(store, fixedIDGen{id: 3}, WithFriendTagSearchTxRunner(&rejectingEmptyTagTxRunner{store: store}))

	renamed, err := svc.RenameTag(context.Background(), 1, 5, "renamed")
	require.NoError(t, err)
	require.Equal(t, "renamed", renamed.Name)

	deleted, err := svc.DeleteTag(context.Background(), 1, 5)
	require.NoError(t, err)
	require.True(t, deleted)
}

type batchEventTxRunner struct {
	store    ConversationStore
	messages []rocketmq.TransactionalMessage
}

func (r *batchEventTxRunner) WithTx(_ context.Context, fn func(tx ConversationStore) error) error {
	return fn(r.store)
}

func (r *batchEventTxRunner) WithEventTx(_ context.Context, message rocketmq.TransactionalMessage, fn func(tx ConversationStore) error) error {
	r.messages = append(r.messages, message)
	return fn(r.store)
}

func (r *batchEventTxRunner) WithEventsTx(_ context.Context, messages []rocketmq.TransactionalMessage, fn func(tx ConversationStore) error) error {
	r.messages = append(r.messages, messages...)
	return fn(r.store)
}

func TestConversationBatchRunnerReceivesSystemAndSearchEvents(t *testing.T) {
	t.Parallel()
	store := servicefakes.NewConversationStore()
	runner := &batchEventTxRunner{store: store}
	svc := newTestConversationService(t, store, runner, WithTransactionalEvents("aim-conversation-events"), WithSearchSourceEvents("aim-search-source-events"))
	conv, err := svc.CreateConversation(context.Background(), ConversationTypeGroup, 1, []int64{1, 2}, "team", "")
	require.NoError(t, err)
	require.Len(t, runner.messages, 1, "create conversation publishes search source event")
	require.Equal(t, "aim-search-source-events", runner.messages[0].Topic)

	runner.messages = nil
	renamed := "renamed"
	_, err = svc.UpdateGroupInfo(context.Background(), conv.ID, 1, &renamed, nil)
	require.NoError(t, err)
	require.Len(t, runner.messages, 2)
	topics := map[string]bool{}
	for _, msg := range runner.messages {
		topics[msg.Topic] = true
	}
	require.True(t, topics["aim-conversation-events"])
	require.True(t, topics["aim-search-source-events"])
}
