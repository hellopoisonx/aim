package service

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newTestTimelineCache(t *testing.T) *RedisTimelineCache {
	t.Helper()

	mr, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(mr.Close)

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rds.Close() })

	return NewRedisTimelineCache(sharedcache.NewTimelineWindow(rds, "test:timeline:cache", 50, time.Minute))
}

func TestRedisTimelineCacheRoundTrip(t *testing.T) {
	cache := newTestTimelineCache(t)
	ctx := context.Background()

	clientMsgID := "client-1"
	createdAt := time.Now().UTC().Truncate(time.Millisecond)
	require.NoError(t, cache.Put(ctx, orm.Message{
		ID:             11,
		Seq:            1,
		ConversationID: 7,
		SenderID:       3,
		MessageType:    "text",
		Content:        pgtypes.JSON(`{"text":"hi"}`),
		ClientMsgID:    &clientMsgID,
		Mentions:       pgtypes.JSON(`["9"]`),
		CreatedAt:      createdAt,
	}))

	messages, newest, err := cache.Range(ctx, 7, 0, 10)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	require.Equal(t, int64(1), newest)

	msg := messages[0]
	require.Equal(t, int64(11), msg.ID)
	require.Equal(t, int64(1), msg.Seq)
	require.Equal(t, int64(7), msg.ConversationID)
	require.Equal(t, int64(3), msg.SenderID)
	require.Equal(t, "text", msg.MessageType)
	require.JSONEq(t, `{"text":"hi"}`, string(msg.Content))
	require.JSONEq(t, `["9"]`, string(msg.Mentions))
	require.NotNil(t, msg.ClientMsgID)
	require.Equal(t, "client-1", *msg.ClientMsgID)
	require.Equal(t, createdAt.UnixMilli(), msg.CreatedAt.UnixMilli())
}

func TestRedisTimelineCacheDirtyMarker(t *testing.T) {
	cache := newTestTimelineCache(t)
	ctx := context.Background()

	dirty, err := cache.IsDirty(ctx, 7)
	require.NoError(t, err)
	require.False(t, dirty)

	require.NoError(t, cache.MarkDirty(ctx, 7))

	dirty, err = cache.IsDirty(ctx, 7)
	require.NoError(t, err)
	require.True(t, dirty)
}

func TestRedisTimelineCacheNilWindowIsDisabled(t *testing.T) {
	cache := NewRedisTimelineCache(nil)
	ctx := context.Background()

	require.NoError(t, cache.Put(ctx, orm.Message{ID: 1, ConversationID: 7}))

	messages, newest, err := cache.Range(ctx, 7, 0, 10)
	require.NoError(t, err)
	require.Empty(t, messages)
	require.Zero(t, newest)

	dirty, err := cache.IsDirty(ctx, 7)
	require.NoError(t, err)
	require.False(t, dirty)
}

func TestRedisTimelineCacheHighWaterMark(t *testing.T) {
	cache := newTestTimelineCache(t)
	ctx := context.Background()

	_, err := cache.Latest(ctx, 7)
	require.ErrorIs(t, err, sharedcache.ErrNotFound)

	require.NoError(t, cache.SetLatest(ctx, 7, 5))
	latest, err := cache.Latest(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, int64(5), latest)

	require.NoError(t, cache.SetLatest(ctx, 7, 2))
	latest, err = cache.Latest(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, int64(5), latest, "the high-water mark only moves forward")
}

func TestRedisTimelineCacheNilWindowHighWater(t *testing.T) {
	cache := NewRedisTimelineCache(nil)
	ctx := context.Background()

	require.NoError(t, cache.SetLatest(ctx, 7, 5))

	_, err := cache.Latest(ctx, 7)
	require.ErrorIs(t, err, sharedcache.ErrNotFound)
}
