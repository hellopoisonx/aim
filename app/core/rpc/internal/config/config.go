package config

import (
	"github.com/hellopoisonx/aim/app/shared/gatewaydir"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"

	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	zrpc.RpcServerConf
	// Cache controls core's short-lived conversation recipient and sender info
	// caches. Invalidation is broadcast through Cache.InvalidateStream.
	Cache                   CacheConf             `json:",optional"`
	PushProducerConf        rocketmq.ProducerConf `json:",optional"`
	DeliveryConsumerConf    rocketmq.ConsumerConf `json:",optional"`
	PresenceConsumerConf    rocketmq.ConsumerConf `json:",optional"`
	TypingConsumerConf      rocketmq.ConsumerConf `json:",optional"`
	ReadReceiptConsumerConf rocketmq.ConsumerConf `json:",optional"`
	// ConversationEventConsumerConf consumes the transactional system message
	// topic with the delivery handler, so system messages share the user
	// message path.
	ConversationEventConsumerConf rocketmq.ConsumerConf `json:",optional"`
	AttachmentParsedConsumerConf  rocketmq.ConsumerConf `json:",optional"`
	FriendApplicationConsumerConf rocketmq.ConsumerConf `json:",optional"`
	TimelineConsumerConf          rocketmq.ConsumerConf `json:",optional"`
	// GroupFanoutThreshold is the fallback member count used when active focus
	// data is unavailable. Below it core writes fan-out; at or above it core
	// pushes a timeline cursor and clients pull. Direct conversations always
	// write fan out regardless of this value.
	GroupFanoutThreshold int `json:",default=50"`
	// FocusFanoutThreshold is the active focus device count at which a group
	// switches from write fan-out to cursor pushes. While fewer devices are
	// viewing the conversation, core pushes the full message body; at or above
	// it core pushes a timeline cursor and clients pull.
	FocusFanoutThreshold int                `json:",default=50"`
	LogicRpc             zrpc.RpcClientConf `json:",optional"`
	GatewayRpc           GatewayRpcConf     `json:",optional"`
	GatewayNodeRegistry  gatewaydir.Conf    `json:",optional"`
	AttachmentRpc        zrpc.RpcClientConf `json:",optional"`
	CacheRedis           RedisConf          `json:",optional"`
	SnowflakeMachineID   int64              `json:",default=1"`
	Presence             PresenceConf       `json:",optional"`
}

type RedisConf struct {
	Addr     string `json:",default=127.0.0.1:6379"`
	Password string `json:",optional"`
	DB       int    `json:",default=0"`
}

type GatewayRpcConf struct {
	ServiceName string              `json:",default=gateway.rpc"`
	Target      string              `json:",default=127.0.0.1:9091"`
	Nodes       []GatewayNodeTarget `json:",optional"`
}

// GatewayNodeTarget configures a per-node gateway client. NodeID must match
// the AIM_GATEWAY_NODE_ID set on the corresponding gateway instance.
type GatewayNodeTarget struct {
	NodeID string `json:"node_id"`
	Target string `json:"target"`
}

type PresenceConf struct {
	TTLSeconds int `json:",default=30"`
}

// CacheConf bounds core's two-level RPC result caches.
type CacheConf struct {
	InvalidateStream       string `json:",optional"`
	L1Capacity             int    `json:",default=2000"`
	RecipientsL1TTLSeconds int    `json:",default=5"`
	RecipientsL2TTLSeconds int    `json:",default=30"`
	SenderInfoL1TTLSeconds int    `json:",default=60"`
	SenderInfoL2TTLSeconds int    `json:",default=300"`
}
