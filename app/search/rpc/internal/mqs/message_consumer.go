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

type MessageConsumer struct {
	ctx     context.Context
	indexer *service.IndexService
}

func NewMessageConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *MessageConsumer {
	return &MessageConsumer{ctx: ctx, indexer: svcCtx.IndexService}
}

// Consume treats the transfer event as a trigger only and re-reads the
// archived authoritative message from logic. The payload is never indexed.
func (c *MessageConsumer) Consume(ctx context.Context, key string, value string) error {
	var event events.TransferEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable search message trigger key=%s: %v", key, err))
		return nil
	}
	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)
	ctx, span := tracing.StartMQConsumerSpan(ctx, "search.rocketmq.message_transfer.consume")
	defer span.End()

	if event.MessageID <= 0 || event.ConversationID <= 0 {
		logc.Alert(ctx, fmt.Sprintf("dropping search message trigger with invalid ids key=%s", key))
		return nil
	}
	err := c.indexer.RefreshProjection(ctx, events.SearchSourceMessage, service.SourceIDForMessage(event.MessageID), event.MessageID)
	if err != nil {
		if service.IsPermanentError(err) {
			logc.Alert(ctx, fmt.Sprintf("dropping invalid search message trigger message=%d: %v", event.MessageID, err))
			return nil
		}
		logc.Alert(ctx, fmt.Sprintf("search message trigger retry message=%d: %v", event.MessageID, err))
		return err
	}
	return nil
}
