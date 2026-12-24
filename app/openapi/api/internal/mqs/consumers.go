package mqs

import (
	"context"

	openapisvc "github.com/hellopoisonx/aim/app/openapi/api/internal/service"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/zeromicro/go-zero/core/service"
)

// TransferConsumer consumes the shared message/system-event topics with an
// OpenAPI-only group. It never changes producer or core/archive offsets.
type TransferConsumer struct {
	delivery *openapisvc.DeliveryService
}

func NewTransferConsumer(svcCtx *svc.ServiceContext) *TransferConsumer {
	return &TransferConsumer{delivery: svcCtx.Delivery}
}

func (c *TransferConsumer) Consume(ctx context.Context, key, value string) error {
	if c == nil || c.delivery == nil {
		return nil
	}
	return c.delivery.HandleTransferEvent(ctx, key, value)
}

// Consumers wires the two independent OpenAPI consumer groups plus the
// webhook dispatcher and reconciliation loop.
func Consumers(ctx context.Context, svcCtx *svc.ServiceContext) []service.Service {
	cfg := svcCtx.Config
	var services []service.Service
	consumer := NewTransferConsumer(svcCtx)
	services = rocketmq.RegisterConsumer(ctx, services, "openapi message transfer", cfg.MessageTransferConsumerConf, consumer.Consume)
	services = rocketmq.RegisterConsumer(ctx, services, "openapi conversation events", cfg.ConversationEventsConsumerConf, consumer.Consume)
	if !cfg.Webhook.Disabled && svcCtx.Delivery != nil {
		intervalMs := cfg.Webhook.PollIntervalMs
		if intervalMs <= 0 {
			intervalMs = 1000
		}
		services = append(services, newDispatcherService(svcCtx, intervalMs))
	}
	if cfg.Reconcile.Enabled && svcCtx.OpenAPI != nil {
		interval := cfg.Reconcile.IntervalSeconds
		if interval <= 0 {
			interval = 30
		}
		services = append(services, newReconcilerService(svcCtx, interval))
	}
	return services
}
