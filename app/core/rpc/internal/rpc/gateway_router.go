package rpc

import (
	"context"
	"errors"
	"fmt"
	"sync"

	gwpb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"
)

// GatewayRouter implements GatewayPusher by dispatching to the client that
// serves the target node. The empty node ID is the default client used by
// single-gateway deployments; an unknown node is an error rather than a guess,
// so a misrouted push is never silently delivered to another node.
//
// A node may be registered statically through configuration or discovered
// through the etcd node directory. Discovered entries win over static ones for
// the same node ID.
type GatewayRouter struct {
	mu        sync.RWMutex
	nodes     map[string]*nodeEntry
	newClient func(target string) GatewayPusher
}

type nodeEntry struct {
	static     GatewayPusher
	discovered *discoveredNode
}

func (e *nodeEntry) client() GatewayPusher {
	if e.discovered != nil {
		return e.discovered.client
	}

	return e.static
}

type discoveredNode struct {
	target string
	client GatewayPusher
}

// NewGatewayRouter creates an empty router; register clients with RegisterNode
// or UpsertDiscoveredNode.
func NewGatewayRouter() *GatewayRouter {
	return &GatewayRouter{
		nodes:     make(map[string]*nodeEntry),
		newClient: func(target string) GatewayPusher { return NewGatewayClient(target) },
	}
}

// RegisterNode registers the statically configured client that serves nodeID.
func (r *GatewayRouter) RegisterNode(nodeID string, client GatewayPusher) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.entry(nodeID).static = client
}

// UpsertDiscoveredNode points nodeID at target, replacing and closing the
// previous client when the address changed.
func (r *GatewayRouter) UpsertDiscoveredNode(nodeID, target string) {
	r.mu.Lock()

	entry := r.entry(nodeID)
	previous := entry.discovered
	if previous != nil && previous.target == target {
		r.mu.Unlock()

		return
	}

	entry.discovered = &discoveredNode{target: target, client: r.newClient(target)}
	r.mu.Unlock()

	if previous != nil {
		_ = previous.client.Close()
	}
}

// RemoveDiscoveredNode drops the directory entry for nodeID. A static client
// registered for the same node keeps serving it.
func (r *GatewayRouter) RemoveDiscoveredNode(nodeID string) {
	r.mu.Lock()

	entry, ok := r.nodes[nodeID]
	if !ok || entry.discovered == nil {
		r.mu.Unlock()

		return
	}

	previous := entry.discovered
	entry.discovered = nil
	r.mu.Unlock()

	_ = previous.client.Close()
}

// entry returns the node's table row, creating it when absent. The caller
// holds the write lock.
func (r *GatewayRouter) entry(nodeID string) *nodeEntry {
	entry, ok := r.nodes[nodeID]
	if !ok {
		entry = &nodeEntry{}
		r.nodes[nodeID] = entry
	}

	return entry
}

func (r *GatewayRouter) clientFor(nodeID string) (GatewayPusher, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry, ok := r.nodes[nodeID]
	if !ok || entry.client() == nil {
		return nil, fmt.Errorf("%w: node %q", errNoGatewayClient, nodeID)
	}

	return entry.client(), nil
}

var errNoGatewayClient = errors.New("no gateway client available")

// PushMessageToNode routes a chat message push to a specific node.
func (r *GatewayRouter) PushMessageToNode(ctx context.Context, nodeID string, req *gwpb.PushMessageReq) (*gwpb.PushMessageResp, error) {
	client, err := r.clientFor(nodeID)
	if err != nil {
		return nil, err
	}
	return client.PushMessageToNode(ctx, nodeID, req)
}

// PushPresenceToNode routes a presence push to a specific node.
func (r *GatewayRouter) PushPresenceToNode(ctx context.Context, nodeID string, req *gwpb.PushPresenceReq) (*gwpb.PushPresenceResp, error) {
	client, err := r.clientFor(nodeID)
	if err != nil {
		return nil, err
	}
	return client.PushPresenceToNode(ctx, nodeID, req)
}

// PushTypingToNode routes a typing push to a specific node.
func (r *GatewayRouter) PushTypingToNode(ctx context.Context, nodeID string, req *gwpb.PushTypingReq) (*gwpb.PushTypingResp, error) {
	client, err := r.clientFor(nodeID)
	if err != nil {
		return nil, err
	}
	return client.PushTypingToNode(ctx, nodeID, req)
}

// PushReadReceiptToNode routes a read-receipt push to a specific node.
func (r *GatewayRouter) PushReadReceiptToNode(ctx context.Context, nodeID string, req *gwpb.PushReadReceiptReq) (*gwpb.PushReadReceiptResp, error) {
	client, err := r.clientFor(nodeID)
	if err != nil {
		return nil, err
	}
	return client.PushReadReceiptToNode(ctx, nodeID, req)
}

// PushFriendApplicationToNode delivers a friend application through the client
// registered for nodeID.
func (r *GatewayRouter) PushFriendApplicationToNode(ctx context.Context, nodeID string, req *gwpb.PushFriendApplicationReq) (*gwpb.PushFriendApplicationResp, error) {
	client, err := r.clientFor(nodeID)
	if err != nil {
		return nil, err
	}
	return client.PushFriendApplicationToNode(ctx, nodeID, req)
}

// Close closes every static and discovered client once. A second call is a
// no-op.
func (r *GatewayRouter) Close() error {
	r.mu.Lock()
	nodes := r.nodes
	r.nodes = make(map[string]*nodeEntry)
	r.mu.Unlock()

	var errs []error

	closed := make(map[GatewayPusher]struct{}, len(nodes))
	for _, entry := range nodes {
		errs = append(errs, closeOnce(closed, entry.static)...)

		if entry.discovered != nil {
			errs = append(errs, closeOnce(closed, entry.discovered.client)...)
		}
	}

	return errors.Join(errs...)
}

func closeOnce(closed map[GatewayPusher]struct{}, client GatewayPusher) []error {
	if client == nil {
		return nil
	}

	if _, ok := closed[client]; ok {
		return nil
	}

	closed[client] = struct{}{}

	if err := client.Close(); err != nil {
		return []error{err}
	}

	return nil
}

var _ GatewayPusher = (*GatewayRouter)(nil)
