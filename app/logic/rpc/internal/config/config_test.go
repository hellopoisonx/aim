package config

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zeromicro/go-zero/core/conf"
)

func TestConfigLoadsLogicYAML(t *testing.T) {
	t.Parallel()

	var c Config
	require.NoError(t, conf.Load("../../etc/logic.yaml", &c))
	require.Equal(t, "logic.rpc", c.Name)
	require.Equal(t, "0.0.0.0:8082", c.ListenOn)
	require.Equal(t, "logic.rpc", c.Etcd.Key)
	require.Equal(t, []string{"etcd:2379"}, c.Etcd.Hosts)
	require.Equal(t, "postgres://user:password@postgres:5432/aim_logic?sslmode=disable", c.Postgres.DataSource)
	require.Equal(t, "redis:6379", c.CacheRedis.Addr)
	require.Equal(t, "rocketmq-proxy:8081", c.TransferProducerConf.Endpoint)
	require.Equal(t, "aim-logic-transfer", c.TransferProducerConf.Group)
	require.Equal(t, "aim-message-transfer", c.TransferProducerConf.Topic)
	require.True(t, c.TransferProducerConf.IsConfigured())
	require.Equal(t, "aim-logic-timeline", c.TimelineProducerConf.Group)
	require.Equal(t, "aim-timeline-events", c.TimelineProducerConf.Topic)
	require.True(t, c.TimelineProducerConf.IsConfigured())
	require.False(t, c.TimelineCache.Disabled)
	require.Equal(t, 200, c.TimelineCache.MaxEntries)
	require.Equal(t, 600, c.TimelineCache.TTLSeconds)
	require.Equal(t, "msg:timeline", c.TimelineCache.Prefix)
	require.Equal(t, "attachment.rpc", c.AttachmentRpc.Etcd.Key)
	require.Equal(t, "logic.rpc", c.Telemetry.Name)
	require.Equal(t, "tempo:4318", c.Telemetry.Endpoint)
	require.InEpsilon(t, 1.0, c.Telemetry.Sampler, 0.0001)
	require.Equal(t, "otlphttp", c.Telemetry.Batcher)
	require.Equal(t, "/v1/traces", c.Telemetry.OtlpHttpPath)
	//nolint:staticcheck
	require.Equal(t, "0.0.0.0", c.Prometheus.Host)
	//nolint:staticcheck
	require.Equal(t, 9194, c.Prometheus.Port)
	//nolint:staticcheck
	require.Equal(t, "/metrics", c.Prometheus.Path)
}

func TestConfigUserCreatedConsumerConf(t *testing.T) {
	t.Parallel()

	var c Config
	require.NoError(t, conf.Load("../../etc/logic.yaml", &c))
	require.True(t, c.IsUserCreatedConsumerConfigured())
	require.Equal(t, "logic-user-created-consumer", c.UserCreatedConsumerConf.Name)
	require.Equal(t, "rocketmq-proxy:8081", c.UserCreatedConsumerConf.Endpoint)
	require.Equal(t, "aim-logic-user-created", c.UserCreatedConsumerConf.Group)
	require.Equal(t, "aim-user-events", c.UserCreatedConsumerConf.Topic)
	require.Equal(t, 1, c.UserCreatedConsumerConf.Concurrency)
}

func TestConfigUserCreatedConsumerConf_NotConfigured(t *testing.T) {
	t.Parallel()

	c := Config{}
	require.False(t, c.IsUserCreatedConsumerConfigured())
}
