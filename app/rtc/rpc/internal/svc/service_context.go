package svc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/zrpc"
	"gorm.io/gorm"

	"github.com/hellopoisonx/aim/app/logic/rpc/client/conversationservice"
	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/rtc/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/rtc/rpc/service"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
	"github.com/hellopoisonx/aim/app/shared/snowflake"
)

type ServiceContext struct {
	Config     config.Config
	DB         *gorm.DB
	DAO        *dao.Store
	IDGen      *snowflake.Snowflake
	RTC        *service.Service
	closeLogic func()
}

func NewServiceContext(c config.Config) *ServiceContext {
	if c.Postgres.DataSource == "" {
		logc.Must(errors.New("rtc service requires Postgres: Postgres.DataSource is empty"))
	}
	if c.LiveKit.InternalURL == "" || c.LiveKit.PublicWSURL == "" {
		logc.Must(errors.New("rtc service requires LiveKit.InternalURL and LiveKit.PublicWSURL"))
	}
	if c.LiveKit.APIKey == "" || c.LiveKit.APISecret == "" {
		logc.Must(errors.New("rtc service requires LiveKit.APIKey and LiveKit.APISecret"))
	}
	if c.LiveKit.TokenTTLSeconds <= 0 || c.LiveKit.EmptyTimeoutSeconds <= 0 ||
		c.LiveKit.DepartureTimeoutSeconds <= 0 || c.LiveKit.MaxParticipants <= 0 ||
		c.LiveKit.RequestTimeoutMs <= 0 {
		logc.Must(errors.New("rtc service LiveKit timeout, TTL and participant limits must be positive"))
	}

	db, err := gormdb.Open(c.Postgres.DataSource)
	if err != nil {
		logc.Must(fmt.Errorf("rtc service requires Postgres: %w", err))
	}
	store := dao.New(db)

	idGen, err := snowflake.NewSnowflake(c.MachineID)
	if err != nil {
		logc.Must(fmt.Errorf("rtc service: snowflake machine id %d: %w", c.MachineID, err))
	}

	logicClient, err := zrpc.NewClient(c.LogicRpc)
	if err != nil {
		logc.Must(fmt.Errorf("rtc service: logic rpc client: %w", err))
	}
	closeLogic := func() {
		if conn := logicClient.Conn(); conn != nil {
			_ = conn.Close()
		}
	}

	roomClient, err := service.NewLiveKitRoomClient(
		c.LiveKit.InternalURL,
		c.LiveKit.APIKey,
		c.LiveKit.APISecret,
		time.Duration(c.LiveKit.RequestTimeoutMs)*time.Millisecond,
	)
	if err != nil {
		closeLogic()
		logc.Must(fmt.Errorf("rtc service: livekit client: %w", err))
	}
	tokenIssuer := service.NewLiveKitTokenIssuer(c.LiveKit.APIKey, c.LiveKit.APISecret)
	directory := conversationDirectory{client: conversationservice.NewConversationService(logicClient)}

	rtcService := service.New(
		storeAdapter{Store: store},
		roomClient,
		tokenIssuer,
		directory,
		idGen,
		service.Config{
			PublicWSURL:      c.LiveKit.PublicWSURL,
			TokenTTL:         time.Duration(c.LiveKit.TokenTTLSeconds) * time.Second,
			EmptyTimeout:     positiveUint32("LiveKit.EmptyTimeoutSeconds", c.LiveKit.EmptyTimeoutSeconds),
			DepartureTimeout: positiveUint32("LiveKit.DepartureTimeoutSeconds", c.LiveKit.DepartureTimeoutSeconds),
			MaxParticipants:  positiveUint32("LiveKit.MaxParticipants", c.LiveKit.MaxParticipants),
			StartingTimeout:  time.Duration(c.Reconcile.StartingTimeoutSeconds) * time.Second,
			JoiningTimeout:   time.Duration(c.Reconcile.JoiningTimeoutSeconds) * time.Second,
		},
		service.WithWebhookVerifier(service.NewLiveKitWebhookVerifier(c.LiveKit.APIKey, c.LiveKit.APISecret)),
	)

	return &ServiceContext{
		Config:     c,
		DB:         db,
		DAO:        store,
		IDGen:      idGen,
		RTC:        rtcService,
		closeLogic: closeLogic,
	}
}

// StartReconciler starts the periodic LiveKit/DB convergence loop when enabled.
func (s *ServiceContext) StartReconciler(parent context.Context) func() {
	if s == nil || s.RTC == nil || !s.Config.Reconcile.Enabled {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	interval := time.Duration(s.Config.Reconcile.IntervalSeconds) * time.Second
	go s.RTC.RunReconciler(ctx, interval)
	return cancel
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
			if closeErr := sqlDB.Close(); closeErr != nil {
				logc.Errorf(context.Background(), "rtc: close postgres: %v", closeErr)
			}
		}
	}
}

type storeAdapter struct {
	*dao.Store
}

func (a storeAdapter) WithTx(ctx context.Context, fn func(tx service.Store) error) error {
	return a.Store.WithTx(ctx, func(tx *dao.Store) error {
		return fn(storeAdapter{Store: tx})
	})
}

type conversationDirectory struct {
	client conversationservice.ConversationService
}

func (d conversationDirectory) MemberIDs(ctx context.Context, conversationID int64) ([]int64, error) {
	resp, err := d.client.GetConversationMembers(ctx, &conversationservice.GetConversationMembersReq{
		ConversationId: conversationID,
	})
	if err != nil {
		if ce := errorx.FromGRPCError(err); ce != nil && ce.Code == errorx.CodeConversationNotFound {
			return []int64{}, nil
		}
		return nil, err
	}
	return resp.GetMemberIds(), nil
}

func positiveUint32(name string, value int) uint32 {
	if value <= 0 || int64(value) > int64(^uint32(0)) {
		logc.Must(fmt.Errorf("rtc config %s out of range: %d", name, value))
	}
	return uint32(value) //nolint:gosec // range validated above.
}
