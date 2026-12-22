package mqs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hellopoisonx/aim/app/search/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/search/rpc/service"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	"github.com/zeromicro/go-zero/core/logc"
)

type SourceChangeConsumer struct {
	ctx     context.Context
	indexer *service.IndexService
}

func NewSourceChangeConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *SourceChangeConsumer {
	return &SourceChangeConsumer{ctx: ctx, indexer: svcCtx.IndexService}
}

func (c *SourceChangeConsumer) Consume(ctx context.Context, key string, value string) (err error) {
	var event events.SearchSourceChangedEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable search source event key=%s: %v", key, err))
		return nil
	}
	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)
	ctx, span := tracing.StartMQConsumerSpan(ctx, "search.rocketmq.source_events.consume")
	defer func() {
		if err != nil {
			tracing.RecordSpanError(span, err)
		}
		span.End()
	}()
	if !service.ValidSourceType(event.SourceType) || event.SourceID == "" || event.EventID <= 0 {
		logc.Alert(ctx, fmt.Sprintf("dropping search source event with invalid source fields key=%s", key))
		return nil
	}
	switch event.Op {
	case events.SearchOpDelete:
		if err := c.indexer.DeleteSource(ctx, event.SourceType, event.SourceID, event.OccurredAt, event.EventID); err != nil {
			return err
		}
		return nil
	case events.SearchOpUpsert:
		err = c.indexer.RefreshProjection(ctx, event.SourceType, event.SourceID, event.EventID)
		if err != nil {
			if service.IsPermanentError(err) {
				logc.Alert(ctx, fmt.Sprintf("dropping invalid search source event %s:%s: %v", event.SourceType, event.SourceID, err))
				return nil
			}
			return err
		}
		return nil
	default:
		logc.Alert(ctx, fmt.Sprintf("dropping search source event with unknown op=%q key=%s", event.Op, key))
		return nil
	}
}
