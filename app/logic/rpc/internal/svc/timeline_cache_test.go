package svc

import (
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/config"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestInitTimelineCacheWiresTheWindow(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(mr.Close)

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rds.Close() })

	svcCtx := &ServiceContext{RedisClient: rds}
	initTimelineCache(svcCtx, config.Config{
		TimelineCache: config.TimelineCacheConf{MaxEntries: 50, TTLSeconds: 60},
	})

	require.NotNil(t, svcCtx.TimelineCache)
}

func TestInitTimelineCacheDisabledKeepsTheServiceNil(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(mr.Close)

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rds.Close() })

	svcCtx := &ServiceContext{RedisClient: rds}
	initTimelineCache(svcCtx, config.Config{
		TimelineCache: config.TimelineCacheConf{Disabled: true},
	})

	require.Nil(t, svcCtx.TimelineCache)
}

func TestInitTimelineCacheWithoutRedisKeepsTheServiceNil(t *testing.T) {
	svcCtx := &ServiceContext{}
	initTimelineCache(svcCtx, config.Config{})

	require.Nil(t, svcCtx.TimelineCache)
}
