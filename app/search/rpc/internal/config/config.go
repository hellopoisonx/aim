package config

//lint:file-ignore SA5008 go-zero conf uses json tag options for defaults.

import (
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	zrpc.RpcServerConf
	Postgres PostgresConf       `json:",optional"`
	LogicRpc zrpc.RpcClientConf `json:",optional"`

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
