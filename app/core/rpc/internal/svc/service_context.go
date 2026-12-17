package svc

import (
	"context"
	"errors"
	"fmt"

	attachmentpb "github.com/hellopoisonx/aim/app/attachment/rpc/pb"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/cache"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/rpc"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	sharedrpc "github.com/hellopoisonx/aim/app/shared/rpc"
	"github.com/hellopoisonx/aim/app/shared/snowflake"

	"github.com/redis/go-redis/v9"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/zrpc"
)

type ServiceContext struct {
	Config      config.Config
	RedisClient *redis.Client
	Snowflake   *snowflake.Snowflake
	// PushProducer publishes gateway push events to the FIFO push topic.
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
	AttachmentClient attachmentpb.AttachmentServiceClient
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

	if s.RedisClient != nil {
		if err := s.RedisClient.Close(); err != nil {
			logx.WithContext(context.Background()).Errorf("failed to close Redis client: %v", err)
		}
	}

	if s.GatewayClient != nil {
		if err := s.GatewayClient.Close(); err != nil {
			logx.WithContext(context.Background()).Errorf("failed to close gateway client: %v", err)
		}
	}
}

func NewServiceContext(c config.Config) *ServiceContext {
	// Redis client
	redisClient := redis.NewClient(&redis.Options{
		Addr:     c.CacheRedis.Addr,
		Password: c.CacheRedis.Password,
		DB:       c.CacheRedis.DB,
	})
	if err := redisClient.Ping(context.Background()).Err(); err != nil {
		logx.WithContext(context.Background()).Errorf("failed to ping Redis at %s: %v", c.CacheRedis.Addr, err)
	} else {
		logx.WithContext(context.Background()).Infof("Redis connected at %s", c.CacheRedis.Addr)
	}

	sf, err := snowflake.NewSnowflake(c.SnowflakeMachineID)
	logx.Must(err)

	var pushProducer *rocketmq.Producer

	if c.PushProducerConf.IsConfigured() {
		producer, err := rocketmq.NewProducer(c.PushProducerConf)
		if err != nil {
			logx.WithContext(context.Background()).Errorf("failed to create push producer: %v", err)
		} else {
			pushProducer = producer
			logx.WithContext(context.Background()).Infof("initializing rocketmq push producer: endpoint=%s topic=%s", c.PushProducerConf.Endpoint, c.PushProducerConf.Topic)
		}
	}

	// Logic RPC is required: every core consumer and push path resolves users
	// and conversations through it, so a missing client is a boot failure.
	if !sharedrpc.Configured(c.LogicRpc) {
		logx.Must(errors.New("core service requires LogicRpc: set Config.LogicRpc"))
	}
	logicClient, err := zrpc.NewClient(c.LogicRpc)
	if err != nil {
		logx.Must(fmt.Errorf("core service: logic rpc client: %w", err))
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
			logx.WithContext(context.Background()).Errorf("failed to create cached presence store: %v", err)
		} else {
			presenceStore = store
		}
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
			logx.WithContext(context.Background()).Infof("gateway client initialized with default target %s", c.GatewayRpc.Target)
		}
		for _, node := range c.GatewayRpc.Nodes {
			if node.NodeID == "" || node.Target == "" {
				logx.WithContext(context.Background()).Errorf("invalid gateway node config: node_id=%q target=%q", node.NodeID, node.Target)
				continue
			}
			router.RegisterNode(node.NodeID, rpc.NewGatewayClient(node.Target))
			logx.WithContext(context.Background()).Infof("gateway node %s registered at %s", node.NodeID, node.Target)
		}
		gatewayClient = router
		gatewayDirectory = rpc.NewGatewayDirectory(c.GatewayNodeRegistry, router)
	}

	return &ServiceContext{
		Config:                  c,
		RedisClient:             redisClient,
		Snowflake:               sf,
		PushProducer:            pushProducer,
		LogicConversationClient: logicConversationClient,
		LogicFriendshipClient:   logicFriendshipClient,
		LogicUserClient:         logicUserClient,
		GatewayClient:           gatewayClient,
		GatewayDirectory:        gatewayDirectory,
		PresenceStore:           presenceStore,
		AttachmentClient:        attachmentClient,
	}
}
