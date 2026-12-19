// Package push owns core's outbound side: resolving which gateway nodes hold a
// user's connections and fanning a push out to them.
package push

import (
	"context"
	"fmt"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"

	"github.com/zeromicro/go-zero/core/logc"
)

// ConversationRecipients is the single member resolver for every core consumer:
// an unconfigured logic client yields no recipients and no error, a failed
// lookup yields the error, an empty conversation yields an empty slice. Callers
// choose their own degradation (skip, retry, fall back to the sender).
func ConversationRecipients(ctx context.Context, svcCtx *svc.ServiceContext, conversationID int64) ([]int64, string, error) {
	if svcCtx.LogicConversationClient == nil {
		return nil, "", nil
	}

	resp, err := svcCtx.LogicConversationClient.GetConversationMembers(ctx, &logicpb.GetConversationMembersReq{
		ConversationId: conversationID,
	})
	if err != nil {
		return nil, "", fmt.Errorf("GetConversationMembers conv %d: %w", conversationID, err)
	}

	return PositiveUniqueIDs(resp.GetMemberIds()), resp.GetConversationType(), nil
}

// ToMemberNodes calls p once per (member, gateway node), skipping fromUserID and
// originNodeID. Every node is attempted; the first failure is returned so the
// caller can decide whether to retry the message.
func ToMemberNodes(ctx context.Context, svcCtx *svc.ServiceContext, memberIDs []int64, fromUserID int64, originNodeID string, p func(memberID int64, nodeID string) error) error {
	var firstErr error

	for _, memberID := range memberIDs {
		if memberID <= 0 || memberID == fromUserID {
			continue
		}

		for _, nodeID := range GatewayNodes(ctx, svcCtx, memberID) {
			if originNodeID != "" && nodeID == originNodeID {
				continue
			}

			if err := p(memberID, nodeID); err != nil {
				logc.Errorf(ctx, "fan-out to member %d on node %s failed: %v", memberID, nodeID, err)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}

	return firstErr
}

// PositiveUniqueIDs keeps the positive ids in order, dropping duplicates.
func PositiveUniqueIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))

	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}

	return out
}

// DefaultGroupFanoutThreshold is the member count core uses when
// GroupFanoutThreshold is not set in the configuration.
const DefaultGroupFanoutThreshold = 50

// WriteFanout reports whether a conversation still receives the full message
// body. Direct conversations always do. A group does while its member count
// stays below threshold; at or above it core pushes a timeline cursor and the
// clients pull. A threshold of zero or less falls back to the default so a
// zero-value Config keeps small groups on write fan-out.
func WriteFanout(conversationType string, memberCount, threshold int) bool {
	if sharedconversation.Type(conversationType) != sharedconversation.TypeGroup {
		return true
	}
	if threshold <= 0 {
		threshold = DefaultGroupFanoutThreshold
	}
	return memberCount < threshold
}
