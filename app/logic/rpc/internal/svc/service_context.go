package svc

import (
	"context"
	"errors"
	"fmt"
	"time"

	attachmentpb "github.com/hellopoisonx/aim/app/attachment/rpc/pb"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service/rbac"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	sharedrpc "github.com/hellopoisonx/aim/app/shared/rpc"
	"github.com/hellopoisonx/aim/app/shared/snowflake"

	"github.com/redis/go-redis/v9"
	"github.com/zeromicro/go-zero/core/logc"
	"gorm.io/gorm"
)

type ServiceContext struct {
	Config                  config.Config
	PermissionChecker       service.PermissionChecker
	UserInfoService         service.UserInfoQuerier
	ConversationService     service.ConversationQuerier
	BotService              *service.BotService
	FriendTagService        *service.FriendshipTagService
	FriendshipService       *service.FriendshipService
	SearchProjectionService *service.SearchProjectionService
	DAO                     *dao.Store
	IDGen                   *snowflake.Snowflake
	// Authorizer decides conversation permissions; nil without Postgres.
	Authorizer       rbac.Authorizer
	CacheManager     *sharedcache.CacheManager
	ConvCache        *sharedcache.TypedCache[orm.Conversation]
	ConvMembersCache *sharedcache.TypedCache[[]orm.ConversationMember]
	UserCache        *sharedcache.TypedCache[orm.UserInfo]
	UserTypeCache    *sharedcache.TypedCache[string]
	FriendshipCache  *sharedcache.TypedCache[[]orm.Friendship]
	BotTokenCache    *sharedcache.TypedCache[dao.BotTokenWithUser]
	// TimelineCache keeps the recent messages of a conversation in Redis. Nil
	// without Redis: the timeline read then falls back to PostgreSQL.
	TimelineCache service.TimelineCache
	// EventProducer publishes conversation events as transactional messages.
	// Nil when RocketMQ is not configured.
	EventProducer *rocketmq.Producer
	// SearchSourceTopic is the transactional topic for search source triggers.
	SearchSourceTopic string
	// TransferProducer publishes accepted messages to the FIFO delivery topic.
	// Nil when RocketMQ is not configured.
	TransferProducer *rocketmq.Producer
	// TimelineProducer publishes timeline events for archived group messages.
	// Nil when RocketMQ is not configured.
	TimelineProducer *rocketmq.Producer
	// RedisClient backs both the cache invalidation stream and the message
	// idempotency store. Nil when CacheRedis is not configured; Close owns it.
	RedisClient *redis.Client
	// MessageService is the chat message write entry; nil without Postgres,
	// Redis or RocketMQ.
	MessageService service.MessageIngestor
}

func NewServiceContext(c config.Config) *ServiceContext {
	svcCtx := &ServiceContext{Config: c}

	idGen, err := snowflake.NewSnowflake(c.MachineID)
	if err != nil {
		logc.Must(fmt.Errorf("failed to create Snowflake generator with machineID=%d: %w", c.MachineID, err))
	}

	svcCtx.IDGen = idGen

	var rds *redis.Client
	if c.CacheRedis.Addr != "" {
		rds = redis.NewClient(&redis.Options{
			Addr:     c.CacheRedis.Addr,
			Password: c.CacheRedis.Password,
			DB:       c.CacheRedis.DB,
		})
	}
	svcCtx.RedisClient = rds
	initSharedCaches(svcCtx, c, rds)

	if c.Postgres.DataSource == "" {
		logc.Must(errors.New("logic service requires Postgres: Config.Postgres.DataSource is empty"))
	}

	db, err := gormdb.Open(c.Postgres.DataSource)
	if err != nil {
		logc.Must(fmt.Errorf("logic service requires Postgres: %w", err))
	}

	store := dao.New(db)
	svcCtx.DAO = store
	limit := c.Dev.TemporaryConversationMessageLimit
	if limit == 0 {
		limit = service.DefaultTemporaryConversationMessageLimit
	}
	authz, err := rbac.New(store)
	if err != nil {
		logc.Must(fmt.Errorf("logic service: casbin authorizer: %w", err))
	}
	svcCtx.Authorizer = authz
	svcCtx.PermissionChecker = service.NewDatabasePermissionChecker(store, authz,
		service.WithPermissionMessageLimit(limit),
		service.WithPermissionCaches(service.DatabasePermissionCheckerCaches{
			Conversation: svcCtx.ConvCache,
			Members:      svcCtx.ConvMembersCache,
			Friendship:   svcCtx.FriendshipCache,
			UserType:     svcCtx.UserTypeCache,
		}),
	)
	searchTopic := c.SearchSourceProducerConf.Topic
	if searchTopic == "" {
		searchTopic = events.TopicSearchSourceEvents
	}
	svcCtx.SearchSourceTopic = searchTopic
	conversationTopic := c.ConversationEventProducerConf.Topic
	producerConf := c.ConversationEventProducerConf
	if !producerConf.IsConfigured() && c.SearchSourceProducerConf.IsConfigured() {
		producerConf = c.SearchSourceProducerConf
		if conversationTopic == "" {
			conversationTopic = events.TopicConversationEvents
		}
	}
	if producerConf.IsConfigured() {
		extraTopics := make([]string, 0, 2)
		if searchTopic != "" && searchTopic != producerConf.Topic {
			extraTopics = append(extraTopics, searchTopic)
		}
		if conversationTopic != "" && conversationTopic != producerConf.Topic && conversationTopic != searchTopic {
			extraTopics = append(extraTopics, conversationTopic)
		}
		producer, err := rocketmq.NewProducer(
			producerConf,
			rocketmq.WithJournalChecker(store.DB()),
			rocketmq.WithExtraTopics(extraTopics...),
		)
		if err != nil {
			logc.Must(fmt.Errorf("logic service: transactional event producer: %w", err))
		}
		svcCtx.EventProducer = producer
		logc.Infof(context.Background(),
			"transactional events: conversation_topic=%s search_topic=%s endpoint=%s",
			conversationTopic, searchTopic, producerConf.Endpoint,
		)
	}

	svcCtx.UserInfoService = service.NewUserInfoService(
		store,
		service.WithUserInfoCache(svcCtx.UserCache),
		service.WithUserTypeCache(svcCtx.UserTypeCache),
		service.WithUserInfoSearchTxRunner(userInfoSearchTxRunner{svc: svcCtx}),
		service.WithUserInfoIDGenerator(idGen),
		service.WithSenderInfoCacheInvalidator(svcCtx.CacheManager),
	)
	svcCtx.BotService = service.NewBotService(store, store,
		service.WithBotTokenCache(svcCtx.BotTokenCache),
		service.WithBotTxRunner(botTxRunner{store: store}),
		service.WithBotSearchTxRunner(botSearchTxRunner{svc: svcCtx}),
		service.WithBotIDGenerator(idGen),
	)
	svcCtx.FriendTagService = service.NewFriendshipTagService(
		store, idGen,
		service.WithFriendTagSearchTxRunner(friendTagSearchTxRunner{svc: svcCtx}),
	)
	svcCtx.FriendshipService = service.NewFriendshipService(
		store,
		service.WithFriendshipSearchTxRunner(friendshipSearchTxRunner{svc: svcCtx}),
		service.WithFriendshipIDGenerator(idGen),
	)
	svcCtx.SearchProjectionService = service.NewSearchProjectionService(store)

	var convOpts []service.ConversationServiceOption
	if conversationTopic != "" && svcCtx.EventProducer != nil {
		convOpts = append(convOpts, service.WithTransactionalEvents(conversationTopic))
	}
	convOpts = append(convOpts, service.WithSearchSourceEvents(searchTopic))

	initTimelineCache(svcCtx, c)

	convOpts = append(convOpts, service.WithConversationCaches(svcCtx.ConvCache, svcCtx.ConvMembersCache))
	convOpts = append(convOpts, service.WithConversationCacheInvalidator(svcCtx.CacheManager))
	convOpts = append(convOpts, service.WithTimelineCache(svcCtx.TimelineCache))
	svcCtx.ConversationService = service.NewConversationService(
		store, authz, idGen,
		conversationTxRunner{store: store, producer: svcCtx.EventProducer},
		convOpts...,
	)

	if limit != service.DefaultTemporaryConversationMessageLimit {
		logc.Infof(context.Background(), "Postgres connected, using DatabasePermissionChecker (temporary conversation message limit=%d), UserInfoService and ConversationService", limit)
	} else {
		logc.Infof(context.Background(), "Postgres connected, using DatabasePermissionChecker, UserInfoService and ConversationService")
	}

	initMessageService(svcCtx, c)
	initTimelineProducer(svcCtx, c)

	return svcCtx
}

func initTimelineCache(svcCtx *ServiceContext, c config.Config) {
	if svcCtx.RedisClient == nil || c.TimelineCache.Disabled {
		return
	}

	ttl := time.Duration(c.TimelineCache.TTLSeconds) * time.Second
	window := sharedcache.NewTimelineWindow(svcCtx.RedisClient, c.TimelineCache.Prefix, c.TimelineCache.MaxEntries, ttl)
	svcCtx.TimelineCache = service.NewRedisTimelineCache(window)

	logc.Infof(context.Background(),
		"timeline window: prefix=%s max_entries=%d ttl=%s",
		c.TimelineCache.Prefix, c.TimelineCache.MaxEntries, ttl,
	)
}

func initMessageService(svcCtx *ServiceContext, c config.Config) {
	if !c.TransferProducerConf.IsConfigured() || svcCtx.RedisClient == nil {
		logc.Alert(context.Background(), "message ingestion disabled: transfer producer or Redis is not configured")
		return
	}

	producer, err := rocketmq.NewProducer(c.TransferProducerConf)
	if err != nil {
		logc.Errorf(context.Background(), "failed to create transfer producer: %v", err)
		return
	}
	svcCtx.TransferProducer = producer

	var attachmentClient attachmentpb.AttachmentServiceClient
	if client := sharedrpc.DialOptional(context.Background(), "AttachmentRpc", c.AttachmentRpc); client != nil {
		attachmentClient = attachmentpb.NewAttachmentServiceClient(client.Conn())
	}

	svcCtx.MessageService = service.NewMessageService(
		svcCtx.PermissionChecker,
		service.NewRedisIdempotencyStore(svcCtx.RedisClient),
		service.NewRocketMQPublisher(producer, c.TransferProducerConf.Topic),
		service.NewGRPCAttachmentValidator(attachmentClient),
		svcCtx.IDGen,
	)

	logc.Infof(context.Background(),
		"message ingestion: topic=%s endpoint=%s attachment_rpc=%t",
		c.TransferProducerConf.Topic, c.TransferProducerConf.Endpoint, attachmentClient != nil,
	)
}

func (s *ServiceContext) StartTransferProducer() {
	if s == nil {
		return
	}
	rocketmq.StartProducer(context.Background(), s.TransferProducer, "rocketmq transfer producer")
}

// conversationTxRunner adapts *dao.Store.WithTx to the service-level
// ConversationStore callback contract. With a producer installed it also
// publishes the conversation event as a RocketMQ transactional message.
type conversationTxRunner struct {
	store    *dao.Store
	producer *rocketmq.Producer
}

func (r conversationTxRunner) WithTx(ctx context.Context, fn func(tx service.ConversationStore) error) error {
	return r.store.WithTx(ctx, func(tx *dao.Store) error {
		return fn(tx)
	})
}

// WithEventTx commits the business rows and the event journal in one database
// transaction and resolves the half message accordingly.
func (r conversationTxRunner) WithEventTx(ctx context.Context, message rocketmq.TransactionalMessage, fn func(tx service.ConversationStore) error) error {
	if r.producer == nil {
		return r.WithTx(ctx, fn)
	}
	return r.producer.SendTransactional(ctx, r.store.DB(), message, func(ctx context.Context, tx *gorm.DB) error {
		return fn(dao.New(tx))
	})
}

func (r conversationTxRunner) WithEventsTx(ctx context.Context, messages []rocketmq.TransactionalMessage, fn func(tx service.ConversationStore) error) error {
	if r.producer == nil || len(messages) == 0 {
		return r.WithTx(ctx, fn)
	}
	return r.producer.SendTransactionalBatch(ctx, r.store.DB(), messages, func(ctx context.Context, tx *gorm.DB) error {
		return fn(dao.New(tx))
	})
}

func (s *ServiceContext) runSearchEventsTx(ctx context.Context, evts []events.SearchSourceChangedEvent, fn func(tx *dao.Store) error) error {
	if s == nil || s.DAO == nil {
		return errors.New("logic service: database is not configured")
	}
	if s.EventProducer == nil || s.SearchSourceTopic == "" {
		return s.DAO.WithTx(ctx, func(tx *dao.Store) error { return fn(tx) })
	}
	messages, err := service.BuildSearchEventMessages(ctx, s.SearchSourceTopic, evts)
	if err != nil {
		return err
	}
	return s.EventProducer.SendTransactionalBatch(ctx, s.DAO.DB(), messages, func(ctx context.Context, tx *gorm.DB) error {
		return fn(dao.New(tx))
	})
}

type userInfoSearchTxRunner struct{ svc *ServiceContext }

func (r userInfoSearchTxRunner) WithUserInfoSearchTx(ctx context.Context, evts []events.SearchSourceChangedEvent, fn func(service.UserInfoStore) error) error {
	return r.svc.runSearchEventsTx(ctx, evts, func(tx *dao.Store) error { return fn(tx) })
}

type botSearchTxRunner struct{ svc *ServiceContext }

func (r botSearchTxRunner) WithBotSearchTx(ctx context.Context, evts []events.SearchSourceChangedEvent, fn func(service.BotManagementQuerier) error) error {
	return r.svc.runSearchEventsTx(ctx, evts, func(tx *dao.Store) error { return fn(tx) })
}

type friendTagSearchTxRunner struct{ svc *ServiceContext }

func (r friendTagSearchTxRunner) WithFriendTagSearchTx(ctx context.Context, evts []events.SearchSourceChangedEvent, fn func(service.FriendTagStore) error) error {
	return r.svc.runSearchEventsTx(ctx, evts, func(tx *dao.Store) error { return fn(tx) })
}

type friendshipSearchTxRunner struct{ svc *ServiceContext }

func (r friendshipSearchTxRunner) WithFriendshipSearchTx(ctx context.Context, evts []events.SearchSourceChangedEvent, fn func(service.FriendshipStore) error) error {
	return r.svc.runSearchEventsTx(ctx, evts, func(tx *dao.Store) error { return fn(tx) })
}

type botTxRunner struct {
	store *dao.Store
}

func (r botTxRunner) WithTx(ctx context.Context, fn func(tx service.BotManagementQuerier) error) error {
	return r.store.WithTx(ctx, func(tx *dao.Store) error {
		return fn(tx)
	})
}

func (s *ServiceContext) StartEventProducer() {
	if s == nil {
		return
	}
	rocketmq.StartProducer(context.Background(), s.EventProducer, "rocketmq event producer")
}

func (s *ServiceContext) StopEventProducer() {
	if s == nil {
		return
	}
	rocketmq.StopProducer(context.Background(), s.EventProducer, "rocketmq event producer")
}

func (s *ServiceContext) StopTransferProducer() {
	if s == nil {
		return
	}
	rocketmq.StopProducer(context.Background(), s.TransferProducer, "rocketmq transfer producer")
}

func initTimelineProducer(svcCtx *ServiceContext, c config.Config) {
	if !c.TimelineProducerConf.IsConfigured() {
		logc.Alert(context.Background(), "timeline events disabled: timeline producer is not configured")
		return
	}

	producer, err := rocketmq.NewProducer(c.TimelineProducerConf)
	if err != nil {
		logc.Errorf(context.Background(), "failed to create timeline producer: %v", err)
		return
	}
	svcCtx.TimelineProducer = producer
}

func (s *ServiceContext) StartTimelineProducer() {
	if s == nil {
		return
	}
	rocketmq.StartProducer(context.Background(), s.TimelineProducer, "rocketmq timeline producer")
}

func (s *ServiceContext) StopTimelineProducer() {
	if s == nil {
		return
	}
	rocketmq.StopProducer(context.Background(), s.TimelineProducer, "rocketmq timeline producer")
}

func (s *ServiceContext) Close() {
	if s == nil {
		return
	}

	if s.CacheManager != nil {
		s.CacheManager.Close()
	}

	if s.RedisClient != nil {
		if err := s.RedisClient.Close(); err != nil {
			logc.Errorf(context.Background(), "failed to close redis: %v", err)
		}
	}
}

func (s *ServiceContext) InvalidateFriendship(ctx context.Context, userID, friendID int64) {
	if s == nil || s.FriendshipCache == nil {
		return
	}

	_ = s.FriendshipCache.Del(ctx, sharedcache.FriendshipKey(userID, friendID))
}

func initSharedCaches(svcCtx *ServiceContext, c config.Config, rds *redis.Client) {
	if rds == nil {
		return
	}

	conf := c.Cache.WithDefaults()
	manager := sharedcache.NewCacheManager(rds, conf.InvalidateStream)
	svcCtx.CacheManager = manager

	l1TTL := time.Duration(conf.L1TTLSeconds) * time.Second
	l2TTL := time.Duration(conf.L2TTLSeconds) * time.Second
	svcCtx.ConvCache = sharedcache.MustTyped[orm.Conversation](manager, sharedcache.NameConversation, l1TTL, l2TTL, conf.L1Capacity)
	svcCtx.ConvMembersCache = sharedcache.MustTyped[[]orm.ConversationMember](manager, sharedcache.NameConversationMembers, l1TTL, l2TTL, conf.L1Capacity)
	svcCtx.UserCache = sharedcache.MustTyped[orm.UserInfo](manager, sharedcache.NameUser, l1TTL, 10*time.Minute, max(conf.L1Capacity, 2000))
	svcCtx.UserTypeCache = sharedcache.MustTyped[string](manager, sharedcache.NameUserType, l1TTL, l2TTL, conf.L1Capacity)
	svcCtx.FriendshipCache = sharedcache.MustTyped[[]orm.Friendship](manager, sharedcache.NameFriendship, l1TTL, l2TTL, conf.L1Capacity)
	svcCtx.BotTokenCache = sharedcache.MustTyped[dao.BotTokenWithUser](manager, sharedcache.NameBotToken, 15*time.Second, 3*time.Minute, min(conf.L1Capacity, 500))
}
