package mqs

import (
	"context"

	"github.com/hellopoisonx/aim/app/search/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/zeromicro/go-zero/core/service"
)

// Consumers builds the search service's independent consumer groups. Each
// source has its own group and offset, so a search retry or slowdown never
// blocks core delivery, logic archiving or gateway push.
func Consumers(ctx context.Context, svcCtx *svc.ServiceContext) []service.Service {
	cfg := svcCtx.Config
	var services []service.Service
	services = rocketmq.RegisterConsumer(ctx, services, "search message transfer", cfg.MessageTransferConsumerConf, NewMessageConsumer(ctx, svcCtx).Consume)
	services = rocketmq.RegisterConsumer(ctx, services, "search system message", cfg.SystemMessageConsumerConf, NewSystemMessageConsumer(ctx, svcCtx).Consume)
	services = rocketmq.RegisterConsumer(ctx, services, "search user events", cfg.UserEventsConsumerConf, NewUserConsumer(ctx, svcCtx).Consume)
	services = rocketmq.RegisterConsumer(ctx, services, "search friend applications", cfg.FriendApplicationsConsumerConf, NewFriendApplicationConsumer(ctx, svcCtx).Consume)
	services = rocketmq.RegisterConsumer(ctx, services, "search source events", cfg.SourceEventsConsumerConf, NewSourceChangeConsumer(ctx, svcCtx).Consume)
	return services
}
