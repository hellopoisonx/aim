package svc

import (
	"context"
	"fmt"
	"time"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/search/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/search/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/search/rpc/service"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
	sharedrpc "github.com/hellopoisonx/aim/app/shared/rpc"

	"github.com/redis/go-redis/v9"
	"github.com/zeromicro/go-zero/core/logc"
	"gorm.io/gorm"
)

// ServiceContext wires the search service, its index writer and the logic
// projection client. Consumers share the same IndexService instance.
type ServiceContext struct {
	Config           config.Config
	DB               *gorm.DB
	DAO              *dao.Store
	Cleaner          *service.TextCleaner
	IndexService     *service.IndexService
	SearchService    *service.SearchService
	ProjectionClient logicpb.SearchProjectionServiceClient
	// RedisClient backs the shared cache invalidation stream. Nil when
	// CacheRedis is not configured; Close owns it.
	RedisClient  *redis.Client
	CacheManager *sharedcache.CacheManager
	SearchCache  *sharedcache.TypedCache[service.SearchResults]
	closeLogic   func()
}

func NewServiceContext(c config.Config) *ServiceContext {
	ctx := context.Background()
	db, err := gormdb.Open(c.Postgres.DataSource)
	if err != nil {
		logc.Must(fmt.Errorf("search service requires Postgres: %w", err))
	}
	store := dao.New(db)
	cleaner := service.NewTextCleaner()

	var rds *redis.Client
	if c.CacheRedis.Addr != "" {
		rds = redis.NewClient(&redis.Options{
			Addr:     c.CacheRedis.Addr,
			Password: c.CacheRedis.Password,
			DB:       c.CacheRedis.DB,
		})
	}

	var projectionClient logicpb.SearchProjectionServiceClient
	var closeLogic func()
	if client := sharedrpc.DialOptional(ctx, "LogicRpc", c.LogicRpc); client != nil {
		projectionClient = logicpb.NewSearchProjectionServiceClient(client.Conn())
		closeLogic = func() {
			if conn := client.Conn(); conn != nil {
				_ = conn.Close()
			}
		}
	}

	searchCache, cacheManager := initSearchCache(c, rds)
	indexService := service.NewIndexService(store, cleaner, projectionClient)
	searchService := service.NewSearchService(store, cleaner, service.WithSearchCache(searchCache))

	return &ServiceContext{
		Config:           c,
		DB:               db,
		DAO:              store,
		Cleaner:          cleaner,
		IndexService:     indexService,
		SearchService:    searchService,
		ProjectionClient: projectionClient,
		RedisClient:      rds,
		CacheManager:     cacheManager,
		SearchCache:      searchCache,
		closeLogic:       closeLogic,
	}
}

func initSearchCache(c config.Config, rds *redis.Client) (*sharedcache.TypedCache[service.SearchResults], *sharedcache.CacheManager) {
	if rds == nil {
		return nil, nil
	}
	conf := c.CacheConf()
	manager := sharedcache.NewCacheManager(rds, conf.InvalidateStream)
	l1TTL := time.Duration(conf.L1TTLSeconds) * time.Second
	l2TTL := time.Duration(conf.L2TTLSeconds) * time.Second
	cache := sharedcache.MustTyped[service.SearchResults](
		manager, sharedcache.NameSearchResults, l1TTL, l2TTL, conf.L1Capacity,
	)
	logc.Infof(context.Background(),
		"search result cache: l1_ttl=%s l2_ttl=%s l1_capacity=%d",
		l1TTL, l2TTL, conf.L1Capacity,
	)
	return cache, manager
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
	if s.closeLogic != nil {
		s.closeLogic()
	}
	if s.DB != nil {
		if sqlDB, err := s.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}
}
