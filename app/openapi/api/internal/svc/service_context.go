// Code scaffolded by goctl. Safe to edit.
package svc

import (
	"context"
	"errors"
	"fmt"
	"time"

	attachmentpb "github.com/hellopoisonx/aim/app/attachment/rpc/pb"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/config"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/middleware"
	openapisvc "github.com/hellopoisonx/aim/app/openapi/api/internal/service"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
	"github.com/hellopoisonx/aim/app/shared/quota"
	sharedrpc "github.com/hellopoisonx/aim/app/shared/rpc"
	"github.com/hellopoisonx/aim/app/shared/snowflake"

	"github.com/redis/go-redis/v9"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/rest"
	"gorm.io/gorm"
)

type ServiceContext struct {
	Config           config.Config
	DB               *gorm.DB
	DAO              *dao.Store
	RedisClient      *redis.Client
	IDGen            *snowflake.Snowflake
	LogicClient      logicpb.OpenAPIBridgeServiceClient
	AttachmentClient attachmentpb.AttachmentServiceClient
	closeLogic       func()
	PolicyEngine     *authz.Engine
	OpenAPI          *openapisvc.Service
	Delivery         *openapisvc.DeliveryService
	PolicyVersions   *authz.RedisVersionReader
	UserQuota        *quota.QuotaStore
	OpenAPIQuota     *quota.QuotaStore

	OpenAPIAuth      rest.Middleware
	OpenAPIRateLimit rest.Middleware
	UserAuth         rest.Middleware
	UserRateLimit    rest.Middleware
}

func NewServiceContext(c config.Config) *ServiceContext {
	if c.Postgres.DataSource == "" {
		logc.Must(errors.New("openapi service requires Postgres: Postgres.DataSource is empty"))
	}
	if c.Auth.AccessSecret == "" {
		logc.Must(errors.New("openapi service requires Auth.AccessSecret"))
	}

	db, err := gormdb.Open(c.Postgres.DataSource)
	if err != nil {
		logc.Must(fmt.Errorf("openapi service requires Postgres: %w", err))
	}

	idGen, err := snowflake.NewSnowflake(c.MachineID)
	if err != nil {
		logc.Must(fmt.Errorf("openapi service: snowflake machine id %d: %w", c.MachineID, err))
	}

	rds := redis.NewClient(&redis.Options{
		Addr:     c.Redis.Addr,
		Password: c.Redis.Password,
		DB:       c.Redis.DB,
	})
	if err := rds.Ping(context.Background()).Err(); err != nil {
		logc.Alert(context.Background(), fmt.Sprintf("openapi service: redis ping failed at %s: %v", c.Redis.Addr, err))
	}

	ctx := context.Background()
	var logicClient logicpb.OpenAPIBridgeServiceClient
	var attachClient attachmentpb.AttachmentServiceClient
	var closeLogic func()
	if rpcClient := sharedrpc.DialOptional(ctx, "LogicRpc", c.LogicRpc); rpcClient != nil {
		logicClient = logicpb.NewOpenAPIBridgeServiceClient(rpcClient.Conn())
		closeLogic = func() { _ = rpcClient.Conn().Close() }
	}
	if rpcClient := sharedrpc.DialOptional(ctx, "AttachmentRpc", c.AttachmentRpc); rpcClient != nil {
		attachClient = attachmentpb.NewAttachmentServiceClient(rpcClient.Conn())
	}

	store := dao.New(db)
	userQuota, err := quota.New(rds, quota.Options{
		KeyPrefix:   "aim:openapi:quota:user",
		Window:      time.Duration(c.UserRateLimitQuota.WindowSeconds) * time.Second,
		MaxRequests: c.UserRateLimitQuota.MaxRequests,
	})
	if err != nil {
		logc.Must(fmt.Errorf("openapi user quota: %w", err))
	}
	openAPIQuota, err := quota.New(rds, quota.Options{
		KeyPrefix:   "aim:openapi:quota",
		Window:      time.Duration(c.OpenAPIRateLimitQuota.WindowSeconds) * time.Second,
		MaxRequests: c.OpenAPIRateLimitQuota.MaxRequests,
	})
	if err != nil {
		logc.Must(fmt.Errorf("openapi credential quota: %w", err))
	}
	versions := authz.NewRedisVersionReader(rds, "")
	engine := authz.NewEngine(store, versions)

	svc := &ServiceContext{
		Config:           c,
		DB:               db,
		DAO:              store,
		RedisClient:      rds,
		IDGen:            idGen,
		LogicClient:      logicClient,
		AttachmentClient: attachClient,
		closeLogic:       closeLogic,
		PolicyEngine:     engine,
		OpenAPI:          openapisvc.New(store, idGen, logicClient, attachClient, engine, versions, c),
		Delivery:         openapisvc.NewDeliveryService(store, engine, c.Webhook),
		PolicyVersions:   versions,
		UserQuota:        userQuota,
		OpenAPIQuota:     openAPIQuota,
		OpenAPIAuth:      middleware.NewOpenAPIAuthMiddleware(store).Handle,
		OpenAPIRateLimit: middleware.NewOpenAPIRateLimitMiddleware(openAPIQuota).Handle,
		UserAuth:         middleware.NewUserAuthMiddleware(c.Auth.AccessSecret).Handle,
		UserRateLimit:    middleware.NewUserRateLimitMiddleware(userQuota).Handle,
	}
	return svc
}

func (s *ServiceContext) Close() {
	if s == nil {
		return
	}
	if s.closeLogic != nil {
		s.closeLogic()
	}
	if s.RedisClient != nil {
		if err := s.RedisClient.Close(); err != nil {
			logc.Errorf(context.Background(), "openapi: close redis: %v", err)
		}
	}
	if s.DB != nil {
		if sqlDB, err := s.DB.DB(); err == nil {
			if err := sqlDB.Close(); err != nil {
				logc.Errorf(context.Background(), "openapi: close postgres: %v", err)
			}
		}
	}
}
