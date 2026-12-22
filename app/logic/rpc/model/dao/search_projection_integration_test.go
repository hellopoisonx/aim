package dao

import (
	"context"
	"testing"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
	"github.com/stretchr/testify/require"
)

func TestIntegrationSearchProjectionQueries(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	truncate(t, store, "conversations", "conversation_members", "messages", "user_info", "friendships", "friend_tags", "friend_tag_assignments")

	_, err := store.CreateUserInfo(ctx, 1, "a@example.com", "Alice", "")
	require.NoError(t, err)
	_, err = store.CreateUserInfo(ctx, 2, "b@example.com", "Bob", "")
	require.NoError(t, err)

	users, err := store.ListSearchProjectionUsers(ctx, "0", 10)
	require.NoError(t, err)
	require.Len(t, users, 2)

	_, err = store.UpsertFriendship(ctx, 1, 2, "accepted")
	require.NoError(t, err)
	_, err = store.UpsertFriendship(ctx, 2, 1, "accepted")
	require.NoError(t, err)
	_, err = store.UpsertFriendship(ctx, 3, 1, "pending")
	require.NoError(t, err)
	tag, err := store.CreateFriendTag(ctx, 10, 1, "work")
	require.NoError(t, err)
	require.NoError(t, store.ReplaceFriendTags(ctx, 1, 2, []int64{tag.ID}))

	friends, err := store.ListSearchProjectionFriendships(ctx, "", 10)
	require.NoError(t, err)
	require.Len(t, friends, 2)
	require.Equal(t, "work", friends[0].Tags)

	appRows, err := store.ListSearchProjectionFriendApplications(ctx, "", 10)
	require.NoError(t, err)
	require.Len(t, appRows, 2, "one canonical accepted direction plus the pending row")

	tagFriends, err := store.ListFriendIDsByTag(ctx, 1, tag.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{2}, tagFriends)

	conv, err := store.CreateConversation(ctx, 7, "group", "team", "", 1)
	require.NoError(t, err)
	_, err = store.AddConversationMembersBatch(ctx, conv.ID, []orm.ConversationMember{
		{UserID: 1, JoinedAt: conv.CreatedAt}, {UserID: 2, JoinedAt: conv.CreatedAt},
	})
	require.NoError(t, err)

	convs, err := store.ListSearchProjectionConversations(ctx, "", 10)
	require.NoError(t, err)
	require.Len(t, convs, 1)
	require.ElementsMatch(t, []int64{1, 2}, []int64(convs[0].MemberIDs))

	_, _, err = store.InsertMessage(ctx, orm.Message{
		ID: 99, ConversationID: conv.ID, SenderID: 1, MessageType: "text",
		Content: pgtypes.JSON(`"hello"`), Mentions: pgtypes.JSON(`[]`),
	})
	require.NoError(t, err)
	msg, err := store.GetMessageByID(ctx, 99)
	require.NoError(t, err)
	require.JSONEq(t, `"hello"`, string(msg.Content))

	msgs, err := store.ListSearchProjectionMessages(ctx, "", 10)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.ElementsMatch(t, []int64{1, 2}, []int64(msgs[0].MemberIDs))
}
