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

type FriendApplicationConsumer struct {
	ctx     context.Context
	indexer *service.IndexService
}

func NewFriendApplicationConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *FriendApplicationConsumer {
	return &FriendApplicationConsumer{ctx: ctx, indexer: svcCtx.IndexService}
}

func (c *FriendApplicationConsumer) Consume(ctx context.Context, key string, value string) (err error) {
	var event events.FriendApplicationEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable search friend application event key=%s: %v", key, err))
		return nil
	}
	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)
	ctx, span := tracing.StartMQConsumerSpan(ctx, "search.rocketmq.friend_applications.consume")
	defer func() {
		if err != nil {
			tracing.RecordSpanError(span, err)
		}
		span.End()
	}()
	requester, recipient := event.RequesterUserID, event.RecipientUserID
	if requester <= 0 || recipient <= 0 {
		// Backward compatibility with older producers: pending is the original
		// direction (UserID→FriendID); accepted/blocked carries the original
		// requester in FriendID and the actor in UserID.
		if event.Status == "pending" {
			requester, recipient = event.UserID, event.FriendID
		} else {
			requester, recipient = event.FriendID, event.UserID
		}
	}
	if requester <= 0 || recipient <= 0 || requester == recipient {
		logc.Alert(ctx, fmt.Sprintf("dropping search friend application event with invalid direction key=%s", key))
		return nil
	}
	sourceID := strconv.FormatInt(requester, 10) + ":" + strconv.FormatInt(recipient, 10)
	err = c.indexer.RefreshProjection(ctx, events.SearchSourceFriendApplication, sourceID, 0)
	if err != nil {
		if service.IsPermanentError(err) {
			logc.Alert(ctx, fmt.Sprintf("dropping invalid search friend application event %s: %v", sourceID, err))
			return nil
		}
		return err
	}
	return nil
}
