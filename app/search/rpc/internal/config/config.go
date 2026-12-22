package config

//lint:file-ignore SA5008 go-zero conf uses json tag options for defaults.

import (
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	zrpc.RpcServerConf
	Postgres PostgresConf       `json:",optional"`
	LogicRpc zrpc.RpcClientConf `json:",optional"`
	// CacheRedis backs the shared two-level search result cache.
	CacheRedis RedisConf          `json:",optional"`
	Cache      sharedcache.Config `json:",optional"`

	MessageTransferConsumerConf    rocketmq.ConsumerConf `json:",optional"`
	SystemMessageConsumerConf      rocketmq.ConsumerConf `json:",optional"`
	UserEventsConsumerConf         rocketmq.ConsumerConf `json:",optional"`
	FriendApplicationsConsumerConf rocketmq.ConsumerConf `json:",optional"`
	SourceEventsConsumerConf       rocketmq.ConsumerConf `json:",optional"`

	Backfill BackfillConf `json:",optional"`
}

type PostgresConf struct {
	DataSource string `json:",optional"`
}

type RedisConf struct {
	Addr     string `json:",default=127.0.0.1:6379"`
	Password string `json:",optional"`
	DB       int    `json:",default=0"`
}

// CacheConf applies shared cache defaults. Search results use shorter TTLs
// than the generic defaults because index rows change continuously and the
// result cache relies on TTL expiry, not per-key invalidation.
func (c Config) CacheConf() sharedcache.Config {
	conf := c.Cache.WithDefaults()
	if c.Cache.L1TTLSeconds <= 0 {
		conf.L1TTLSeconds = 5
	}
	if c.Cache.L2TTLSeconds <= 0 {
		conf.L2TTLSeconds = 30
	}
	return conf
}

// BackfillConf bounds the one-off historical backfill process.
type BackfillConf struct {
	BatchSize  int `json:",default=200"`
	IntervalMs int `json:",default=1000"`
}

func (c BackfillConf) NormalizedBatchSize() int {
	if c.BatchSize <= 0 {
		return 200
	}
	return c.BatchSize
}

func (c BackfillConf) NormalizedIntervalMs() int {
	if c.IntervalMs < 0 {
		return 0
	}
	return c.IntervalMs
}
