package config

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zeromicro/go-zero/core/conf"
)

func TestConfigLoadsSearchYAMLAndIndependentConsumerGroups(t *testing.T) {
	t.Parallel()
	var c Config
	require.NoError(t, conf.Load("../../etc/search.yaml", &c))
	require.Equal(t, "search.rpc", c.Name)
	require.Equal(t, "0.0.0.0:8083", c.ListenOn)
	require.Equal(t, "search.rpc", c.Etcd.Key)
	require.Equal(t, "logic.rpc", c.LogicRpc.Etcd.Key)
	require.Contains(t, c.Postgres.DataSource, "aim_search")
	require.Equal(t, "redis:6379", c.CacheRedis.Addr)
	require.Equal(t, 2000, c.Cache.L1Capacity)
	require.Equal(t, 5, c.Cache.L1TTLSeconds)
	require.Equal(t, 30, c.Cache.L2TTLSeconds)
	//nolint:staticcheck
	require.Equal(t, 9197, c.Prometheus.Port)

	groups := []string{
		c.MessageTransferConsumerConf.Group,
		c.SystemMessageConsumerConf.Group,
		c.UserEventsConsumerConf.Group,
		c.FriendApplicationsConsumerConf.Group,
		c.SourceEventsConsumerConf.Group,
	}
	seen := map[string]bool{}
	for _, group := range groups {
		require.NotEmpty(t, group)
		require.False(t, seen[group], "consumer group %s must be independent", group)
		seen[group] = true
	}
	require.Equal(t, "aim-search-message-transfer", c.MessageTransferConsumerConf.Group)
	require.Equal(t, "aim-message-transfer", c.MessageTransferConsumerConf.Topic)
	require.Equal(t, 1, c.MessageTransferConsumerConf.Concurrency)
	require.Equal(t, 200, c.Backfill.BatchSize)
	require.Equal(t, 1000, c.Backfill.IntervalMs)
}

func TestCacheConfUsesSearchDefaults(t *testing.T) {
	t.Parallel()
	conf := (Config{}).CacheConf()
	require.Equal(t, 1000, conf.L1Capacity)
	require.Equal(t, 5, conf.L1TTLSeconds)
	require.Equal(t, 30, conf.L2TTLSeconds)
	require.NotEmpty(t, conf.InvalidateStream)
}
