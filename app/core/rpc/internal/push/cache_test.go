package push

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/cache"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

type countingConversationClient struct {
	logicpb.ConversationServiceClient
	calls     int
	memberIDs []int64
	convType  string
}

func (c *countingConversationClient) GetConversationMembers(context.Context, *logicpb.GetConversationMembersReq, ...grpc.CallOption) (*logicpb.GetConversationMembersResp, error) {
	c.calls++
	return &logicpb.GetConversationMembersResp{
		MemberIds:        c.memberIDs,
		ConversationType: c.convType,
	}, nil
}

type countingUserClient struct {
	logicpb.UserServiceClient
	calls    int
	nickname string
	email    string
}

func (c *countingUserClient) GetUserInfo(context.Context, *logicpb.GetUserInfoReq, ...grpc.CallOption) (*logicpb.GetUserInfoResp, error) {
	c.calls++
	return &logicpb.GetUserInfoResp{
		User: &logicpb.UserInfoResponse{Nickname: c.nickname, Email: c.email},
	}, nil
}

func newCacheTestServiceContext(t *testing.T) (*svc.ServiceContext, *miniredis.Miniredis) {
	t.Helper()

	mr, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(mr.Close)

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rds.Close() })

	manager := sharedcache.NewCacheManager(rds, "test:core:push:cache:"+t.Name())
	t.Cleanup(manager.Close)

	return &svc.ServiceContext{
		RedisClient:  rds,
		CacheManager: manager,
		ConversationRecipientsCache: sharedcache.MustTyped[cache.ConversationRecipients](
			manager, sharedcache.NameConversationRecipients, time.Minute, time.Minute, 10,
		),
		SenderInfoCache: sharedcache.MustTyped[cache.SenderInfo](
			manager, sharedcache.NameSenderInfo, time.Minute, time.Minute, 10,
		),
	}, mr
}

func TestConversationRecipientsCachesRPCLookup(t *testing.T) {
	svcCtx, _ := newCacheTestServiceContext(t)
	client := &countingConversationClient{memberIDs: []int64{7, 7, 8}, convType: "group"}
	svcCtx.LogicConversationClient = client

	ctx := context.Background()
	ids, convType, err := ConversationRecipients(ctx, svcCtx, 42)
	require.NoError(t, err)
	require.Equal(t, []int64{7, 8}, ids)
	require.Equal(t, "group", convType)
	require.Equal(t, 1, client.calls)

	ids, convType, err = ConversationRecipients(ctx, svcCtx, 42)
	require.NoError(t, err)
	require.Equal(t, []int64{7, 8}, ids)
	require.Equal(t, "group", convType)
	require.Equal(t, 1, client.calls, "second lookup is served from cache")
}

func TestSenderInfoForUserCachesRPCLookup(t *testing.T) {
	svcCtx, _ := newCacheTestServiceContext(t)
	client := &countingUserClient{nickname: "alice", email: "alice@example.com"}
	svcCtx.LogicUserClient = client

	ctx := context.Background()
	info, err := SenderInfoForUser(ctx, svcCtx, 7)
	require.NoError(t, err)
	require.Equal(t, "alice", info.GetName())
	require.Equal(t, "alice@example.com", info.GetEmail())
	require.Equal(t, 1, client.calls)

	info, err = SenderInfoForUser(ctx, svcCtx, 7)
	require.NoError(t, err)
	require.Equal(t, "alice", info.GetName())
	require.Equal(t, 1, client.calls, "second lookup is served from cache")
}

func TestConversationRecipientsInvalidatedByAnotherInstance(t *testing.T) {
	svcCtx, mr := newCacheTestServiceContext(t)
	client := &countingConversationClient{memberIDs: []int64{7, 8}, convType: "group"}
	svcCtx.LogicConversationClient = client

	ctx := context.Background()
	_, _, err := ConversationRecipients(ctx, svcCtx, 42)
	require.NoError(t, err)
	require.Equal(t, 1, client.calls)

	// Simulate logic publishing an invalidation after a membership change.
	otherRds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer otherRds.Close()
	otherManager := sharedcache.NewCacheManager(otherRds, "test:core:push:cache:"+t.Name())
	defer otherManager.Close()
	require.NoError(t, otherManager.Invalidate(ctx, sharedcache.NameConversationRecipients, sharedcache.ConversationRecipientsKey(42)))

	require.Eventually(t, func() bool {
		client.memberIDs = []int64{7, 8, 9}
		ids, _, err := ConversationRecipients(ctx, svcCtx, 42)
		return err == nil && len(ids) == 3
	}, 2*time.Second, 20*time.Millisecond)
	require.Equal(t, 2, client.calls)
}
