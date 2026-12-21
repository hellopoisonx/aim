package push

import (
	"context"

	"sort"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
)

// PartitionMembers splits recipients into online members grouped by gateway
// node and offline members. When presence tracking is configured, the whole
// recipient list is resolved with a single GetUserGatewayNodesBatch round trip
// instead of one lookup per member, so the cost tracks the number of gateway
// nodes rather than the number of members. A presence lookup error is returned
// so the consumer can retry instead of dropping the message or misrouting it.
// Without presence tracking (single-gateway development), every member counts
// as online and GatewayNodes falls back to the default node.
func PartitionMembers(ctx context.Context, svcCtx *svc.ServiceContext, memberIDs []int64) (map[string][]int64, []int64, error) {
	recipients := PositiveUniqueIDs(memberIDs)
	byNode := make(map[string][]int64)
	var offline []int64

	nodesByUser := make(map[int64][]string)
	if svcCtx.PresenceStore != nil {
		var err error
		nodesByUser, err = svcCtx.PresenceStore.GetUserGatewayNodesBatch(ctx, recipients)
		if err != nil {
			return nil, nil, err
		}
	}

	for _, memberID := range recipients {
		if svcCtx.PresenceStore != nil {
			nodes := nodesByUser[memberID]
			if len(nodes) == 0 {
				offline = append(offline, memberID)
				continue
			}

			for _, nodeID := range nodes {
				byNode[nodeID] = append(byNode[nodeID], memberID)
			}
			continue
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
