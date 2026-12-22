package config

import (
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	zrpc.RpcServerConf
	Postgres                  PostgresConf          `json:",optional"`
	ArchiveConsumerConf       rocketmq.ConsumerConf `json:",optional"`
	UserCreatedConsumerConf   rocketmq.ConsumerConf `json:",optional"`
	SystemMessageConsumerConf rocketmq.ConsumerConf `json:",optional"`
	BotWebhookConsumerConf    rocketmq.ConsumerConf `json:",optional"`
	// ConversationEventProducerConf publishes group system messages as
	// transactional transfer events; logic's archive consumer and core's
	// delivery consumer handle them on the same path as user messages.
	ConversationEventProducerConf rocketmq.ProducerConf `json:",optional"`
	// SearchSourceProducerConf configures the transactional topic used to
	// trigger search index refresh from logic mutations.
	SearchSourceProducerConf rocketmq.ProducerConf `json:",optional"`
	// TransferProducerConf publishes accepted messages to the FIFO delivery
	// topic consumed by core.
	TransferProducerConf rocketmq.ProducerConf `json:",optional"`
	// TimelineProducerConf publishes one event per archived group message so
	// core can push a cursor to large groups. Nil-safe: archive works without it.
	TimelineProducerConf rocketmq.ProducerConf `json:",optional"`
	// AttachmentRpc validates attachment message references.
	AttachmentRpc zrpc.RpcClientConf `json:",optional"`
	CacheRedis    RedisConf          `json:",optional"`
	Cache         sharedcache.Config `json:",optional"`
	// TimelineCache warms the recent messages of a conversation in Redis so a
	// large-group client can pull the bodies it was told to pull without
	// hitting PostgreSQL.
	TimelineCache TimelineCacheConf `json:",optional"`
	Dev           DevConf           `json:",optional"`
	MachineID     int64             `json:",default=1"`
}

type PostgresConf struct {
	DataSource string `json:",optional"`
}

type RedisConf struct {
	Addr     string `json:",default=127.0.0.1:6379"`
	Password string `json:",optional"`
	DB       int    `json:",default=0"`
}

// TimelineCacheConf 配置大群读扩散时的消息正文缓存（Redis 时间线窗口）。
type TimelineCacheConf struct {
	// Disabled 关闭时间线窗口缓存，默认启用。
	Disabled bool `json:",default=false"`
	// MaxEntries 单个会话窗口保留的最新消息条数。
	MaxEntries int `json:",default=200"`
	// TTLSeconds 窗口空闲多久后过期（秒）。
	TTLSeconds int `json:",default=600"`
	// Prefix Redis key 前缀。
	Prefix string `json:",optional"`
}

// DevConf 用于开发/压测场景下的可调旋钮，生产配置请保持默认值。
type DevConf struct {
	// TemporaryConversationMessageLimit 控制非好友（临时会话）单会话累计可发送的消息上限。
	// 默认 10。设为 0 或负数表示不限制（仅供开发/压测使用）。
	TemporaryConversationMessageLimit int64 `json:",default=10"`
}

// IsUserCreatedConsumerConfigured returns true if the user-created consumer is properly configured.
func (c *Config) IsUserCreatedConsumerConfigured() bool {
	return c.UserCreatedConsumerConf.IsConfigured()
}

// IsBotWebhookConsumerConfigured returns true if the bot-webhook consumer is properly configured.
func (c *Config) IsBotWebhookConsumerConfigured() bool {
	return c.BotWebhookConsumerConf.IsConfigured()
}
