package cache

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestCachedPresenceStoreCachesGatewayNodes(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	store, err := NewCachedPresenceStore(rds, 30)
	require.NoError(t, err)

	ctx := context.Background()
	require.NoError(t, store.SetUserOnline(ctx, 42, "device-a", "gw-a"))

	nodes, err := store.GetUserGatewayNodes(ctx, 42)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"gw-a"}, nodes)

	err = rds.SAdd(ctx, "aim:user_gateway:42", "gw-b").Err()
	require.NoError(t, err)

	nodes, err = store.GetUserGatewayNodes(ctx, 42)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"gw-a"}, nodes)

	store.l1.Del("presence:42")
	nodes, err = store.GetUserGatewayNodes(ctx, 42)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"gw-a", "gw-b"}, nodes)
}

func TestCachedPresenceStoreIsUserOnline(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	store, err := NewCachedPresenceStore(rds, 30)
	require.NoError(t, err)

	online, err := store.IsUserOnline(context.Background(), 100)
	require.NoError(t, err)
	require.False(t, online)

	require.NoError(t, store.SetUserOnline(context.Background(), 100, "device-a", "gw-a"))
	online, err = store.IsUserOnline(context.Background(), 100)
	require.NoError(t, err)
	require.True(t, online)
}

func TestCachedPresenceStoreGetUserGatewayNodesBatch(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	store, err := NewCachedPresenceStore(rds, 30)
	require.NoError(t, err)

	ctx := context.Background()
	require.NoError(t, store.SetUserOnline(ctx, 42, "device-a", "gw-a"))
	require.NoError(t, store.SetUserOnline(ctx, 42, "device-b", "gw-b"))
	require.NoError(t, store.SetUserOnline(ctx, 43, "device-c", "gw-a"))

	// Duplicates and non-positive ids are collapsed; an unknown user is offline (empty).
	nodes, err := store.GetUserGatewayNodesBatch(ctx, []int64{42, 43, 44, 44, 0, -1})
	require.NoError(t, err)
	require.Len(t, nodes, 3)
	require.ElementsMatch(t, []string{"gw-a", "gw-b"}, nodes[42])
	require.ElementsMatch(t, []string{"gw-a"}, nodes[43])
	require.Empty(t, nodes[44])

	// Hits are served from L1, so a direct Redis change stays invisible until the entry is dropped.
	require.NoError(t, rds.SAdd(ctx, "aim:user_gateway:42", "gw-c").Err())
	nodes, err = store.GetUserGatewayNodesBatch(ctx, []int64{42})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"gw-a", "gw-b"}, nodes[42])

	store.l1.Del("presence:42")
	nodes, err = store.GetUserGatewayNodesBatch(ctx, []int64{42})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"gw-a", "gw-b", "gw-c"}, nodes[42])
}

func TestCachedPresenceStoreGetUserGatewayNodesBatchReturnsRedisError(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	store, err := NewCachedPresenceStore(rds, 30)
	require.NoError(t, err)

	mr.Close()

	_, err = store.GetUserGatewayNodesBatch(context.Background(), []int64{1, 2})
	require.Error(t, err)
}
