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

type SystemMessageConsumer struct {
	ctx     context.Context
	indexer *service.IndexService
}

func NewSystemMessageConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *SystemMessageConsumer {
	return &SystemMessageConsumer{ctx: ctx, indexer: svcCtx.IndexService}
}

// Consume handles group system messages published on aim-conversation-events.
func (c *SystemMessageConsumer) Consume(ctx context.Context, key string, value string) (err error) {
	var event events.TransferEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable search system message trigger key=%s: %v", key, err))
		return nil
	}
	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)
	ctx, span := tracing.StartMQConsumerSpan(ctx, "search.rocketmq.system_message.consume")
	defer func() {
		if err != nil {
			tracing.RecordSpanError(span, err)
		}
		span.End()
	}()
	if !event.IsSystem {
		return nil
	}
	if event.MessageID <= 0 || event.ConversationID <= 0 {
		logc.Alert(ctx, fmt.Sprintf("dropping search system message trigger with invalid ids key=%s", key))
		return nil
	}
	err = c.indexer.RefreshProjection(ctx, events.SearchSourceMessage, service.SourceIDForMessage(event.MessageID), event.MessageID)
	if err != nil {
		if service.IsPermanentError(err) {
			logc.Alert(ctx, fmt.Sprintf("dropping invalid search system message trigger message=%d: %v", event.MessageID, err))
			return nil
		}
		return err
	}
	return nil
}
