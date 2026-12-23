package svc

import (
	"context"
	"errors"
	"fmt"
	"time"

	attachmentpb "github.com/hellopoisonx/aim/app/attachment/rpc/pb"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/cache"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/rpc"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	sharedrpc "github.com/hellopoisonx/aim/app/shared/rpc"
	"github.com/hellopoisonx/aim/app/shared/snowflake"

	"github.com/redis/go-redis/v9"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/zrpc"
)

type ServiceContext struct {
	Config      config.Config
	RedisClient *redis.Client
	Snowflake   *snowflake.Snowflake
	// PushProducer publishes gateway push batches and offline push events.
	// Nil when RocketMQ is not configured.
	PushProducer            *rocketmq.Producer
	LogicConversationClient logicpb.ConversationServiceClient
	LogicFriendshipClient   logicpb.FriendshipServiceClient
	LogicUserClient         logicpb.UserServiceClient
	GatewayClient           rpc.GatewayPusher
	// GatewayDirectory follows the etcd node directory. Nil when it is not
	// configured.
	GatewayDirectory *rpc.GatewayDirectory
	PresenceStore    cache.PresenceDirectory
	FocusDirectory   cache.FocusDirectory
	AttachmentClient attachmentpb.AttachmentServiceClient
	// CacheManager owns core's L1 caches and the shared invalidation loop.
	CacheManager                *sharedcache.CacheManager
	ConversationRecipientsCache *sharedcache.TypedCache[cache.ConversationRecipients]
	SenderInfoCache             *sharedcache.TypedCache[cache.SenderInfo]
}

// StartPushProducer connects the push producer. The RPC server starts
// regardless: a broker outage surfaces as push publish errors instead of a
// crash loop.
func (s *ServiceContext) StartPushProducer() {
	if s == nil {
		return
	}
	rocketmq.StartProducer(context.Background(), s.PushProducer, "rocketmq push producer")
}

func (s *ServiceContext) Close() {
	rocketmq.StopProducer(context.Background(), s.PushProducer, "rocketmq push producer")

	if s.CacheManager != nil {
		s.CacheManager.Close()
	}

	if s.RedisClient != nil {
		if err := s.RedisClient.Close(); err != nil {
			logc.Errorf(context.Background(), "failed to close Redis client: %v", err)
		}
	}

	if s.GatewayClient != nil {
		if err := s.GatewayClient.Close(); err != nil {
			logc.Errorf(context.Background(), "failed to close gateway client: %v", err)
		}
	}
}

func NewServiceContext(c config.Config) *ServiceContext {
	redisClient := redis.NewClient(&redis.Options{
		Addr:     c.CacheRedis.Addr,
		Password: c.CacheRedis.Password,
		DB:       c.CacheRedis.DB,
	})
	if err := redisClient.Ping(context.Background()).Err(); err != nil {
		logc.Errorf(context.Background(), "failed to ping Redis at %s: %v", c.CacheRedis.Addr, err)
	} else {
		logc.Infof(context.Background(), "Redis connected at %s", c.CacheRedis.Addr)
	}

	svcCtx := &ServiceContext{
		Config:      c,
		RedisClient: redisClient,
	}

	initCaches(svcCtx, c)

	sf, err := snowflake.NewSnowflake(c.SnowflakeMachineID)
	logc.Must(err)

	var pushProducer *rocketmq.Producer

	if c.PushProducerConf.IsConfigured() {
		producer, err := rocketmq.NewProducer(c.PushProducerConf, rocketmq.WithExtraTopics(events.TopicOfflinePush, events.TopicDeadLetter))
		if err != nil {
			logc.Errorf(context.Background(), "failed to create push producer: %v", err)
		} else {
			pushProducer = producer
			logc.Infof(context.Background(), "initializing rocketmq push producer: endpoint=%s topic=%s", c.PushProducerConf.Endpoint, c.PushProducerConf.Topic)
		}
	}

	// Logic RPC is required: every core consumer and push path resolves users
	// and conversations through it, so a missing client is a boot failure.
	if !sharedrpc.Configured(c.LogicRpc) {
		logc.Must(errors.New("core service requires LogicRpc: set Config.LogicRpc"))
	}
	logicClient, err := zrpc.NewClient(c.LogicRpc)
	if err != nil {
		logc.Must(fmt.Errorf("core service: logic rpc client: %w", err))
	}
	logicConversationClient := logicpb.NewConversationServiceClient(logicClient.Conn())
	logicFriendshipClient := logicpb.NewFriendshipServiceClient(logicClient.Conn())
	logicUserClient := logicpb.NewUserServiceClient(logicClient.Conn())

	var attachmentClient attachmentpb.AttachmentServiceClient
	if client := sharedrpc.DialOptional(context.Background(), "AttachmentRpc", c.AttachmentRpc); client != nil {
		attachmentClient = attachmentpb.NewAttachmentServiceClient(client.Conn())
	}

	// Presence store (nil if not configured); it shares the owned RedisClient.
	var presenceStore cache.PresenceDirectory
	if c.Presence.TTLSeconds > 0 {
		if store, err := cache.NewCachedPresenceStore(redisClient, c.Presence.TTLSeconds); err != nil {
			logc.Errorf(context.Background(), "failed to create cached presence store: %v", err)
		} else {
			presenceStore = store
		}
	}
	// Focus directory reads the gateway focus index to choose write fan-out
	// versus cursor pushes per message. Nil when Redis is not configured, in
	// which case consumers fall back to the member-count threshold.
	var focusDirectory cache.FocusDirectory
	if dir := cache.NewRedisFocusDirectory(redisClient); dir != nil {
		focusDirectory = dir
	}

	// Gateway RPC client (nil if not configured).
	// Uses GatewayRouter to support both single-gateway and multi-gateway routing.
	var gatewayClient rpc.GatewayPusher
	var gatewayDirectory *rpc.GatewayDirectory

	if c.GatewayRpc.Target != "" || len(c.GatewayRpc.Nodes) > 0 || c.GatewayNodeRegistry.IsConfigured() {
		router := rpc.NewGatewayRouter()
		if c.GatewayRpc.Target != "" {
			gw := rpc.NewGatewayClient(c.GatewayRpc.Target)
			router.RegisterNode("", gw)
			logc.Infof(context.Background(), "gateway client initialized with default target %s", c.GatewayRpc.Target)
		}
		for _, node := range c.GatewayRpc.Nodes {
			if node.NodeID == "" || node.Target == "" {
				logc.Alert(context.Background(), fmt.Sprintf("invalid gateway node config: node_id=%q target=%q", node.NodeID, node.Target))
				continue
			}
			router.RegisterNode(node.NodeID, rpc.NewGatewayClient(node.Target))
			logc.Infof(context.Background(), "gateway node %s registered at %s", node.NodeID, node.Target)
		}
		gatewayClient = router
		gatewayDirectory = rpc.NewGatewayDirectory(c.GatewayNodeRegistry, router)
	}

	svcCtx.Snowflake = sf
	svcCtx.PushProducer = pushProducer
	svcCtx.LogicConversationClient = logicConversationClient
	svcCtx.LogicFriendshipClient = logicFriendshipClient
	svcCtx.LogicUserClient = logicUserClient
	svcCtx.GatewayClient = gatewayClient
	svcCtx.GatewayDirectory = gatewayDirectory
	svcCtx.PresenceStore = presenceStore
	svcCtx.FocusDirectory = focusDirectory
	svcCtx.AttachmentClient = attachmentClient

	return svcCtx
}

func initCaches(svcCtx *ServiceContext, c config.Config) {
	if svcCtx == nil || svcCtx.RedisClient == nil {
		return
	}

	conf := c.Cache
	if conf.L1Capacity <= 0 {
		conf.L1Capacity = 2000
	}
	if conf.RecipientsL1TTLSeconds <= 0 {
		conf.RecipientsL1TTLSeconds = 5
	}
	if conf.RecipientsL2TTLSeconds <= 0 {
		conf.RecipientsL2TTLSeconds = 30
	}
	if conf.SenderInfoL1TTLSeconds <= 0 {
		conf.SenderInfoL1TTLSeconds = 60
	}
	if conf.SenderInfoL2TTLSeconds <= 0 {
		conf.SenderInfoL2TTLSeconds = 300
	}

	manager := sharedcache.NewCacheManager(svcCtx.RedisClient, conf.InvalidateStream)
	svcCtx.CacheManager = manager
	svcCtx.ConversationRecipientsCache = sharedcache.MustTyped[cache.ConversationRecipients](
		manager,
		sharedcache.NameConversationRecipients,
		time.Duration(conf.RecipientsL1TTLSeconds)*time.Second,
		time.Duration(conf.RecipientsL2TTLSeconds)*time.Second,
		conf.L1Capacity,
	)
	svcCtx.SenderInfoCache = sharedcache.MustTyped[cache.SenderInfo](
		manager,
		sharedcache.NameSenderInfo,
		time.Duration(conf.SenderInfoL1TTLSeconds)*time.Second,
		time.Duration(conf.SenderInfoL2TTLSeconds)*time.Second,
		conf.L1Capacity,
	)
}
