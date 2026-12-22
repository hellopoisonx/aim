package mqs

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/hellopoisonx/aim/app/search/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/search/rpc/service"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	"github.com/zeromicro/go-zero/core/logc"
)

type UserConsumer struct {
	ctx     context.Context
	indexer *service.IndexService
}

func NewUserConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *UserConsumer {
	return &UserConsumer{ctx: ctx, indexer: svcCtx.IndexService}
}

func (c *UserConsumer) Consume(ctx context.Context, key string, value string) (err error) {
	var event events.UserCreatedEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable search user event key=%s: %v", key, err))
		return nil
	}
	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)
	ctx, span := tracing.StartMQConsumerSpan(ctx, "search.rocketmq.user_events.consume")
	defer func() {
		if err != nil {
			tracing.RecordSpanError(span, err)
		}
		span.End()
	}()
	if event.UserID <= 0 {
		logc.Alert(ctx, fmt.Sprintf("dropping search user event with invalid user_id key=%s", key))
		return nil
	}
	err = c.indexer.RefreshProjection(ctx, events.SearchSourceUser, strconv.FormatInt(event.UserID, 10), 0)
	if err != nil {
		if service.IsPermanentError(err) {
			logc.Alert(ctx, fmt.Sprintf("dropping invalid search user event user=%d: %v", event.UserID, err))
			return nil
		}
		return err
	}
	return nil
}
