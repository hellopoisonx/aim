// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1
//lint:file-ignore SA5008 go-zero conf uses json tag options for defaults.

package config

import (
	"fmt"
	"net"
	"os"

	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/gatewaydir"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"

	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

// WebSocketFrameBatch bounds opportunistic coalescing of queued server frames
// into one FRAME_TYPE_FRAME_BATCH message. It only applies to clients that
// negotiate the aim.batch subprotocol; every other client keeps one frame per
// message.
type WebSocketFrameBatch struct {
	Enabled   bool `json:",default=true"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
	MaxFrames int  `json:",default=64"`   //nolint:staticcheck // go-zero conf uses json tag options for defaults.
	// MaxBytes must stay below the client's single-message read limit
	// (coder/websocket clients default to 32 KiB).
	MaxBytes int `json:",default=24576"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
}

type Config struct {
	rest.RestConf
	// search RPC exposes reference-only UnifiedSearch.
	SearchRpc zrpc.RpcClientConf
	// rtc RPC owns LiveKit call lifecycle and membership authorization.
	RtcRpc   zrpc.RpcClientConf
	AuthRpc  zrpc.RpcClientConf
	LogicRpc zrpc.RpcClientConf
	Auth     struct {
		AccessSecret string
	}
	WebSocket struct {
		OriginPatterns  []string `json:",optional"`
		ReadLimit       int64    `json:",default=32768"` // max bytes per frame //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		WriteLimit      int64    `json:",default=32768"` // max bytes per frame //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		PongWait        int      `json:",default=30"`    // seconds to wait for pong //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		PingPeriod      int      `json:",default=15"`    // seconds between pings //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		MaxMsgSize      int64    `json:",default=32768"` // max WS message size in bytes //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		ServerAckDelay  int      `json:",default=5"`     // seconds to delay ack response //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		HeartbeatInterv int      `json:",default=30"`    // seconds between heartbeats //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		// FrameBatch bounds opportunistic coalescing of queued server frames into
		// one FRAME_TYPE_FRAME_BATCH message. It only applies to clients that
		// negotiate the aim.batch subprotocol; every other client keeps one
		// frame per message.
		FrameBatch WebSocketFrameBatch `json:",optional"`
	}
	Redis struct {
		// Addr is the Redis server address.
		Addr string `json:",default=127.0.0.1:6379"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		// Password is optional for Redis authentication.
		Password string `json:",optional"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		// DB is the Redis database number.
		DB int `json:",default=0"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		// PresenceTTL is the TTL for presence heartbeat in seconds.
		PresenceTTL int `json:",default=45"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		// FocusTTL is the TTL for the per-device focused-conversation state in seconds.
		FocusTTL int `json:",default=120"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
	}
	RocketMQ struct {
		// Endpoint is the RocketMQ proxy gRPC address.
		Endpoint string `json:",default=rocketmq-proxy:8081"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		// AccessKey and SecretKey are optional ACL credentials.
		AccessKey string `json:",optional"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		SecretKey string `json:",optional"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		// PresenceTopic overrides the presence topic; empty means
		// events.TopicPresence.
		PresenceTopic string `json:",optional"`
		// TypingTopic overrides the typing topic; empty means
		// events.TopicTyping.
		TypingTopic string `json:",optional"`
		// ReadReceiptTopic overrides the read-receipt topic (FIFO, keyed by
		// conversation id); empty means events.TopicReadReceipt.
		ReadReceiptTopic string `json:",optional"`
		// FriendApplicationTopic is the topic core consumes to fan friend
		// application pushes out to every gateway node.
		FriendApplicationTopic string `json:",default=aim-friend-application-events"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
		PushTopic              string `json:",default=aim-gateway-push"`
		// ProducerGroup is the broker-visible producer group of the gateway
		// event producer.
		ProducerGroup string `json:",default=aim-gateway-producer"`
	}
	PushConsumer rocketmq.ConsumerConf `json:",optional"`
	// PushFlushTimeoutMs bounds how long the push consumer waits for the
	// frames of one broker batch to hit their sockets before acknowledging the
	// batch. Frames still in flight are left to the connection writers, so the
	// next batch queues behind them and gets coalesced. 0 waits for every write.
	PushFlushTimeoutMs int `json:",default=50"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
	AttachmentRpc      zrpc.RpcClientConf
	// GatewayNodeID identifies this gateway instance for the directory service.
	// Populated from env AIM_GATEWAY_NODE_ID; startup fails if empty.
	GatewayNodeID string `json:",optional"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
	GatewayRpc    zrpc.RpcServerConf
	// GatewayNodeRegistry publishes this node in the etcd directory core
	// watches. Empty Hosts disables publishing.
	GatewayNodeRegistry gatewaydir.Conf `json:",optional"`
	// GatewayAdvertiseAddr is the address core dials to reach this node's
	// GatewayService. Populated from env AIM_GATEWAY_ADVERTISE_ADDR; when
	// empty it defaults to the hostname and the GatewayRpc port.
	GatewayAdvertiseAddr string `json:",optional"`
	// RateLimitQuota configures the per-(device_id, user_id) sliding-window
	// rate limit applied at the gateway entry point.
	RateLimitQuota RateLimitQuotaConf `json:",optional"`
	// BotRateLimitQuota configures the per-TokenID rate limit applied to Bot
	// OpenAPI endpoints. The two buckets are kept disjoint by KeyPrefix.
	BotRateLimitQuota RateLimitQuotaConf `json:",optional"`
	// Cors configures cross-origin resource sharing for the REST server.
	Cors CorsConf `json:",optional"`
}

// RateLimitQuotaConf configures a Redis sliding-window rate limit applied at
// the gateway entry point. MaxRequests <= 0 disables the limiter (the store
// is constructed as nil and the middlewares pass through).
type RateLimitQuotaConf struct {
	// WindowSeconds is the rolling window in seconds. Values <= 0 disable
	// the limiter.
	WindowSeconds int `json:",default=60"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
	// MaxRequests is the maximum number of allowed requests per Window per
	// (device_id, user_id) bucket. Values <= 0 disable the limiter.
	MaxRequests int64 `json:",default=100"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
}

// CorsConf configures CORS for the REST server.
type CorsConf struct {
	// Enabled enables CORS middleware. Defaults to false.
	Enabled bool `json:",default=false"` //nolint:staticcheck // go-zero conf uses json tag options for defaults.
	// Origins is the list of allowed origins. Defaults to ["*"] when empty.
	Origins []string `json:",optional"`
}

// EventTopics resolves the presence, typing and read-receipt topics, falling
// back to the constants shared with core in app/shared/events.
func (c *Config) EventTopics() (presence, typing, readReceipt string) {
	return topicOrDefault(c.RocketMQ.PresenceTopic, events.TopicPresence),
		topicOrDefault(c.RocketMQ.TypingTopic, events.TopicTyping),
		topicOrDefault(c.RocketMQ.ReadReceiptTopic, events.TopicReadReceipt)
}

func topicOrDefault(configured, fallback string) string {
	if configured == "" {
		return fallback
	}

	return configured
}

// nodeIDEnvVar is where the deployment injects this gateway's node identity.
const nodeIDEnvVar = "AIM_GATEWAY_NODE_ID"

// AdvertiseAddrEnvVar is the environment variable that sets GatewayAdvertiseAddr.
const AdvertiseAddrEnvVar = "AIM_GATEWAY_ADVERTISE_ADDR"

// ApplyEnv derives configuration from the process environment.
//
// It is the single place where the gateway reads deployment identity from the
// environment, so NewServiceContext stays a pure constructor that tests can
// call with an explicit config.
func (c *Config) ApplyEnv(getenv func(string) string) {
	if getenv == nil {
		return
	}

	if c.GatewayNodeID == "" {
		c.GatewayNodeID = getenv(nodeIDEnvVar)
	}

	if c.GatewayAdvertiseAddr == "" {
		c.GatewayAdvertiseAddr = getenv(AdvertiseAddrEnvVar)
	}
}

// AdvertiseAddr returns the address core dials to reach this node, and whether
// it was derived from the hostname instead of configured.
func (c *Config) AdvertiseAddr() (addr string, derived bool, err error) {
	if c.GatewayAdvertiseAddr != "" {
		return c.GatewayAdvertiseAddr, false, nil
	}

	host, err := os.Hostname()
	if err != nil {
		return "", false, fmt.Errorf("gateway advertise address: %w", err)
	}

	_, port, err := net.SplitHostPort(c.GatewayRpc.ListenOn)
	if err != nil {
		return "", false, fmt.Errorf("gateway advertise address from listen on %q: %w", c.GatewayRpc.ListenOn, err)
	}

	return net.JoinHostPort(host, port), true, nil
}
