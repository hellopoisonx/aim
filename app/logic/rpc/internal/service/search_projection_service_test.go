package service

import (
	"context"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"
	"github.com/stretchr/testify/require"
)

type fakeProjectionStore struct {
	users         map[int64]orm.UserInfo
	friendships   map[string]orm.Friendship
	tags          map[string][]orm.FriendTag
	conversations map[int64]orm.Conversation
	members       map[int64][]orm.ConversationMember
	messages      map[int64]orm.Message

	listUsers         []orm.UserInfo
	listFriends       []dao.SearchProjectionFriendRow
	listApplications  []dao.SearchProjectionFriendApplicationRow
	listConversations []dao.SearchProjectionConversationRow
	listMessages      []dao.SearchProjectionMessageRow
}

func (f *fakeProjectionStore) GetUserInfoByID(_ context.Context, id int64) (orm.UserInfo, error) {
	row, ok := f.users[id]
	if !ok {
		return orm.UserInfo{}, dao.ErrNotFound
	}
	return row, nil
}

func (f *fakeProjectionStore) GetFriendshipByPair(_ context.Context, userID, friendID int64) (orm.Friendship, error) {
	row, ok := f.friendships[pairSourceID(userID, friendID)]
	if !ok {
		return orm.Friendship{}, dao.ErrNotFound
	}
	return row, nil
}

func (f *fakeProjectionStore) ListFriendTagsForFriend(_ context.Context, userID, friendID int64) ([]orm.FriendTag, error) {
	return f.tags[pairSourceID(userID, friendID)], nil
}

func (f *fakeProjectionStore) GetConversation(_ context.Context, id int64) (orm.Conversation, error) {
	row, ok := f.conversations[id]
	if !ok {
		return orm.Conversation{}, dao.ErrNotFound
	}
	return row, nil
}

func (f *fakeProjectionStore) GetConversationMembers(_ context.Context, conversationID int64) ([]orm.ConversationMember, error) {
	return f.members[conversationID], nil
}

func (f *fakeProjectionStore) GetMessageByID(_ context.Context, id int64) (orm.Message, error) {
	row, ok := f.messages[id]
	if !ok {
		return orm.Message{}, dao.ErrNotFound
	}
	return row, nil
}

func (f *fakeProjectionStore) ListSearchProjectionUsers(context.Context, string, int) ([]orm.UserInfo, error) {
	return f.listUsers, nil
}

func (f *fakeProjectionStore) ListSearchProjectionFriendships(context.Context, string, int) ([]dao.SearchProjectionFriendRow, error) {
	return f.listFriends, nil
}

func (f *fakeProjectionStore) ListSearchProjectionFriendApplications(context.Context, string, int) ([]dao.SearchProjectionFriendApplicationRow, error) {
	return f.listApplications, nil
}

func (f *fakeProjectionStore) ListSearchProjectionConversations(context.Context, string, int) ([]dao.SearchProjectionConversationRow, error) {
	return f.listConversations, nil
}

func (f *fakeProjectionStore) ListSearchProjectionMessages(context.Context, string, int) ([]dao.SearchProjectionMessageRow, error) {
	return f.listMessages, nil
}

func testTime(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func TestSearchProjectionGetUser(t *testing.T) {
	t.Parallel()
	store := &fakeProjectionStore{users: map[int64]orm.UserInfo{
		7: {ID: 7, Nickname: "Alice", Email: "a@example.com", Status: shareduser.StatusEnabled, CreatedAt: testTime(1000), UpdatedAt: testTime(2000)},
		8: {ID: 8, Nickname: "Disabled", Status: shareduser.StatusDisabled},
	}}
	svc := NewSearchProjectionService(store)

	p, err := svc.Get(context.Background(), "user", "7")
	require.NoError(t, err)
	require.Equal(t, "user", p.SourceType)
	require.Equal(t, "7", p.SourceID)
	require.True(t, p.IsPublic)
	require.Equal(t, []string{"Alice", "a@example.com"}, p.TextFields)
	require.Equal(t, int64(1000), p.SourceCreatedAt)
	require.Equal(t, int64(2000), p.SourceUpdatedAt)
	require.False(t, p.Deleted)

	disabled, err := svc.Get(context.Background(), "user", "8")
	require.NoError(t, err)
	require.True(t, disabled.Deleted)
}

func TestSearchProjectionGetFriendAndApplication(t *testing.T) {
	t.Parallel()
	store := &fakeProjectionStore{
		friendships: map[string]orm.Friendship{
			"1:2": {UserID: 1, FriendID: 2, Status: FriendshipStatusAccepted, CreatedAt: testTime(10), UpdatedAt: testTime(20)},
			"2:1": {UserID: 2, FriendID: 1, Status: FriendshipStatusPending, CreatedAt: testTime(10), UpdatedAt: testTime(30)},
		},
		tags: map[string][]orm.FriendTag{"1:2": {{Name: "Work"}, {Name: "核心"}}},
	}
	svc := NewSearchProjectionService(store)

	friend, err := svc.Get(context.Background(), "friend", "1:2")
	require.NoError(t, err)
	require.Equal(t, int64(1), friend.UserID)
	require.Equal(t, int64(2), friend.FriendID)
	require.Equal(t, []int64{1}, friend.VisibleUserIDs)
	require.Equal(t, "tags", friend.ContentType)
	require.Equal(t, []string{"Work 核心"}, friend.TextFields)
	require.False(t, friend.Deleted)

	pendingFriend, err := svc.Get(context.Background(), "friend", "2:1")
	require.NoError(t, err)
	require.True(t, pendingFriend.Deleted)

	app, err := svc.Get(context.Background(), "friend_application", "1:2")
	require.NoError(t, err)
	require.Equal(t, []int64{1, 2}, app.VisibleUserIDs)
	require.Equal(t, "relation", app.ContentType)
	require.Empty(t, app.TextFields)
	require.Equal(t, int64(20), app.SourceUpdatedAt)
}

func TestSearchProjectionGetConversationAndMessage(t *testing.T) {
	t.Parallel()
	store := &fakeProjectionStore{
		conversations: map[int64]orm.Conversation{
			9:  {ID: 9, Name: "研发群", IsActive: true, CreatedAt: testTime(50)},
			10: {ID: 10, Name: "gone", IsActive: false, CreatedAt: testTime(60)},
		},
		members: map[int64][]orm.ConversationMember{
			9:  {{UserID: 1}, {UserID: 2}},
			10: {{UserID: 3}},
		},
		messages: map[int64]orm.Message{
			99:  {ID: 99, ConversationID: 9, MessageType: "text", Content: pgtypes.JSON(`"Hello"`), CreatedAt: testTime(70)},
			100: {ID: 100, ConversationID: 9, MessageType: "image", Content: pgtypes.JSON(`{"schema":"aim.attachment.v1"}`), CreatedAt: testTime(80)},
			101: {ID: 101, ConversationID: 9, MessageType: "system", Content: pgtypes.JSON(`{"event":"member_joined"}`), CreatedAt: testTime(90)},
		},
	}
	svc := NewSearchProjectionService(store)

	conv, err := svc.Get(context.Background(), "conversation", "9")
	require.NoError(t, err)
	require.Equal(t, []int64{1, 2}, conv.VisibleUserIDs)
	require.Equal(t, []string{"研发群"}, conv.TextFields)
	require.False(t, conv.Deleted)

	inactive, err := svc.Get(context.Background(), "conversation", "10")
	require.NoError(t, err)
	require.True(t, inactive.Deleted)

	msg, err := svc.Get(context.Background(), "message", "99")
	require.NoError(t, err)
	require.Equal(t, "text", msg.ContentType)
	require.Equal(t, []string{`"Hello"`}, msg.TextFields)
	require.Equal(t, int64(99), msg.LastEventID)
	require.Equal(t, []int64{1, 2}, msg.VisibleUserIDs)

	att, err := svc.Get(context.Background(), "message", "100")
	require.NoError(t, err)
	require.Equal(t, "attachment", att.ContentType)
	sys, err := svc.Get(context.Background(), "message", "101")
	require.NoError(t, err)
	require.Equal(t, "system", sys.ContentType)
}

func TestSearchProjectionNotFoundAndInvalid(t *testing.T) {
	t.Parallel()
	svc := NewSearchProjectionService(&fakeProjectionStore{})

	_, err := svc.Get(context.Background(), "user", "404")
	var codeErr *errorx.CodeError
	require.ErrorAs(t, err, &codeErr)
	require.Equal(t, errorx.CodeNotFound, codeErr.Code)

	_, err = svc.Get(context.Background(), "bogus", "1")
	require.ErrorAs(t, err, &codeErr)
	require.Equal(t, errorx.CodeBadInput, codeErr.Code)

	_, err = svc.Get(context.Background(), "friend", "bad")
	require.ErrorAs(t, err, &codeErr)
	require.Equal(t, errorx.CodeBadInput, codeErr.Code)
}

func TestSearchProjectionListPagination(t *testing.T) {
	t.Parallel()
	store := &fakeProjectionStore{listUsers: []orm.UserInfo{
		{ID: 1, Nickname: "A", Status: shareduser.StatusEnabled},
		{ID: 2, Nickname: "B", Status: shareduser.StatusEnabled},
		{ID: 3, Nickname: "C", Status: shareduser.StatusEnabled},
	}}
	svc := NewSearchProjectionService(store)
	rows, next, hasMore, err := svc.List(context.Background(), "user", "", 2)
	require.NoError(t, err)
	require.Len(t, rows, 2, "limit+1 fetch trims to requested page size")
	require.Equal(t, "2", next)
	require.True(t, hasMore)

	_, _, _, err = svc.List(context.Background(), "bogus", "", 2)
	require.Error(t, err)
}

func TestSearchProjectionListConversationAndMessage(t *testing.T) {
	t.Parallel()
	store := &fakeProjectionStore{
		listConversations: []dao.SearchProjectionConversationRow{{
			ID: 9, Name: "team", IsActive: true, MemberIDs: pgtypes.Int64Array{1, 2}, CreatedAt: testTime(5),
		}},
		listMessages: []dao.SearchProjectionMessageRow{{
			ID: 99, ConversationID: 9, MessageType: "text", Content: pgtypes.JSON(`"hello"`), MemberIDs: pgtypes.Int64Array{1}, CreatedAt: testTime(6),
		}},
	}
	svc := NewSearchProjectionService(store)
	convs, _, _, err := svc.List(context.Background(), "conversation", "", 10)
	require.NoError(t, err)
	require.Equal(t, "9", convs[0].SourceID)
	require.Equal(t, []int64{1, 2}, convs[0].VisibleUserIDs)
	msgs, _, _, err := svc.List(context.Background(), "message", "", 10)
	require.NoError(t, err)
	require.Equal(t, int64(99), msgs[0].MessageID)
	require.Equal(t, "99", msgs[0].SourceID)
}
