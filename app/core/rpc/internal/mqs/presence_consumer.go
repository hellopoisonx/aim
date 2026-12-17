package mqs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/push"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	gwpb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"

	"github.com/zeromicro/go-zero/core/logc"
)

// PresenceConsumer consumes events.TopicPresence and fans out to friends' gateway nodes.
type PresenceConsumer struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPresenceConsumer(ctx context.Context, svcCtx *svc.ServiceContext) *PresenceConsumer {
	return &PresenceConsumer{ctx: ctx, svcCtx: svcCtx}
}

// Consume implements the rocketmq handler interface.
func (c *PresenceConsumer) Consume(ctx context.Context, key string, value string) error {
	logc.Infof(ctx, "consuming presence event, key=%s", key)

	var event events.PresenceEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("dropping undecodable presence event key=%s: %v payload=%q", key, err, value))
		return nil
	}

	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)

	ctx, span := tracing.StartMQConsumerSpan(ctx, "core.rocketmq.presence.consume")
	defer span.End()

	logc.Infof(ctx, "presence event: user=%d status=%s node=%s",
		event.UserID, event.Status, event.GatewayNodeID)

	// Get friends of the user whose presence changed.
	if c.svcCtx.LogicFriendshipClient == nil {
		logc.Debugf(ctx, "no friendship client configured, skipping presence fan-out for user=%d", event.UserID)
		return nil
	}

	friendsResp, err := c.svcCtx.LogicFriendshipClient.ListFriends(ctx, &logicpb.ListFriendsReq{
		UserId: event.UserID,
	})
	if err != nil {
		logc.Errorf(ctx, "ListFriends failed for user %d: %v", event.UserID, err)
		return err
	}

	// For each friend, find their gateway node(s) and push.
	for _, friend := range friendsResp.GetFriends() {
		friendID := friend.GetFriendId()
		if friendID <= 0 {
			continue
		}

		nodeIDs := push.GatewayNodes(ctx, c.svcCtx, friendID)

		for _, nodeID := range nodeIDs {
			req := &gwpb.PushPresenceReq{
				UserId:       event.UserID,
				Status:       event.Status,
				UpdatedAt:    event.UpdatedAt,
				TargetUserId: friendID,
			}

			if _, err := c.svcCtx.GatewayClient.PushPresenceToNode(ctx, nodeID, req); err != nil {
				logc.Alert(ctx, fmt.Sprintf("PushPresence to node %s for friend %d failed: %v", nodeID, friendID, err))
				continue
			}

			logc.Debugf(ctx, "presence pushed: user=%d status=%s to friend=%d via node=%s",
				event.UserID, event.Status, friendID, nodeID)
		}
	}

	return nil
}
