package push

import (
	"context"
	"fmt"
	"sort"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
)

// PartitionMembers splits recipients into online members grouped by gateway
// node and offline members. When presence tracking is configured, every member
// is checked with IsUserOnline first; a presence lookup error is returned so the
// consumer can retry instead of dropping the message or misrouting it. Without
// presence tracking (single-gateway development), every member counts as online
// and GatewayNodes falls back to the default node.
func PartitionMembers(ctx context.Context, svcCtx *svc.ServiceContext, memberIDs []int64) (map[string][]int64, []int64, error) {
	byNode := make(map[string][]int64)
	var offline []int64

	for _, memberID := range PositiveUniqueIDs(memberIDs) {
		if svcCtx.PresenceStore != nil {
			online, err := svcCtx.PresenceStore.IsUserOnline(ctx, memberID)
			if err != nil {
				return nil, nil, fmt.Errorf("presence lookup for user %d: %w", memberID, err)
			}
			if !online {
				offline = append(offline, memberID)
				continue
			}
		}

		for _, nodeID := range GatewayNodes(ctx, svcCtx, memberID) {
			byNode[nodeID] = append(byNode[nodeID], memberID)
		}
	}

	return byNode, offline, nil
}

// SortedNodeIDs returns the node IDs in stable order so batch publication is
// deterministic.
func SortedNodeIDs(byNode map[string][]int64) []string {
	nodes := make([]string, 0, len(byNode))
	for nodeID := range byNode {
		nodes = append(nodes, nodeID)
	}
	sort.Strings(nodes)

	return nodes
}
