package svc

import (
	"context"
	"fmt"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/search/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/search/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/search/rpc/service"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
	sharedrpc "github.com/hellopoisonx/aim/app/shared/rpc"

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
	closeLogic       func()
}

func NewServiceContext(c config.Config) *ServiceContext {
	ctx := context.Background()
	db, err := gormdb.Open(c.Postgres.DataSource)
	if err != nil {
		logc.Must(fmt.Errorf("search service requires Postgres: %w", err))
	}
	store := dao.New(db)
	cleaner := service.NewTextCleaner()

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

	indexService := service.NewIndexService(store, cleaner, projectionClient)
	searchService := service.NewSearchService(store, cleaner)

	return &ServiceContext{
		Config:           c,
		DB:               db,
		DAO:              store,
		Cleaner:          cleaner,
		IndexService:     indexService,
		SearchService:    searchService,
		ProjectionClient: projectionClient,
		closeLogic:       closeLogic,
	}
}

func (s *ServiceContext) Close() {
	if s == nil {
		return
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
