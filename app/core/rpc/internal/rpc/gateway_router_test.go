package rpc

import (
	"context"
	"errors"
	"testing"

	gwpb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"
	"github.com/stretchr/testify/require"
)

type fakePusher struct {
	node     string
	calls    int
	closed   int
	closeErr error
}

func (f *fakePusher) record(nodeID string) {
	f.node = nodeID
	f.calls++
}

func (f *fakePusher) PushMessageToNode(_ context.Context, nodeID string, _ *gwpb.PushMessageReq) (*gwpb.PushMessageResp, error) {
	f.record(nodeID)
	return &gwpb.PushMessageResp{Success: true}, nil
}

func (f *fakePusher) PushPresenceToNode(_ context.Context, nodeID string, _ *gwpb.PushPresenceReq) (*gwpb.PushPresenceResp, error) {
	f.record(nodeID)
	return &gwpb.PushPresenceResp{Success: true}, nil
}

func (f *fakePusher) PushTypingToNode(_ context.Context, nodeID string, _ *gwpb.PushTypingReq) (*gwpb.PushTypingResp, error) {
	f.record(nodeID)
	return &gwpb.PushTypingResp{Success: true}, nil
}

func (f *fakePusher) PushReadReceiptToNode(_ context.Context, nodeID string, _ *gwpb.PushReadReceiptReq) (*gwpb.PushReadReceiptResp, error) {
	f.record(nodeID)
	return &gwpb.PushReadReceiptResp{Success: true}, nil
}

func (f *fakePusher) PushFriendApplicationToNode(_ context.Context, nodeID string, _ *gwpb.PushFriendApplicationReq) (*gwpb.PushFriendApplicationResp, error) {
	f.record(nodeID)
	return &gwpb.PushFriendApplicationResp{Success: true}, nil
}

func (f *fakePusher) Close() error {
	f.closed++
	return f.closeErr
}

var _ GatewayPusher = (*fakePusher)(nil)

func TestGatewayRouterRoutesOnlyRegisteredNodes(t *testing.T) {
	router := NewGatewayRouter()
	client := &fakePusher{}
	router.RegisterNode("node-a", client)

	_, err := router.PushMessageToNode(context.Background(), "node-b", &gwpb.PushMessageReq{})
	require.ErrorIs(t, err, errNoGatewayClient)
	require.Zero(t, client.calls, "an unknown node must not receive another node's traffic")

	resp, err := router.PushMessageToNode(context.Background(), "node-a", &gwpb.PushMessageReq{})
	require.NoError(t, err)
	require.True(t, resp.GetSuccess())
	require.Equal(t, "node-a", client.node)
}

func TestGatewayRouterEmptyNodeUsesDefaultClient(t *testing.T) {
	router := NewGatewayRouter()
	client := &fakePusher{}
	router.RegisterNode("", client)

	_, err := router.PushPresenceToNode(context.Background(), "", &gwpb.PushPresenceReq{})
	require.NoError(t, err)
	require.Equal(t, 1, client.calls)
}

func TestGatewayRouterCloseClosesEveryClientOnce(t *testing.T) {
	router := NewGatewayRouter()
	first := &fakePusher{}
	second := &fakePusher{}
	router.RegisterNode("", first)
	router.RegisterNode("node-a", second)
	router.RegisterNode("node-b", second)

	require.NoError(t, router.Close())
	require.Equal(t, 1, first.closed)
	require.Equal(t, 1, second.closed)

	failing := &fakePusher{closeErr: errors.New("close failed")}
	router.RegisterNode("node-c", failing)
	require.ErrorIs(t, router.Close(), failing.closeErr)
	require.NoError(t, router.Close(), "a second Close is a no-op")
}

func newDiscoveryRouter(t *testing.T) (*GatewayRouter, map[string]*fakePusher) {
	t.Helper()

	created := make(map[string]*fakePusher)
	router := NewGatewayRouter()
	router.newClient = func(target string) GatewayPusher {
		client := &fakePusher{node: target}
		created[target] = client

		return client
	}

	return router, created
}

func TestGatewayRouterPrefersDiscoveredNode(t *testing.T) {
	router, created := newDiscoveryRouter(t)

	static := &fakePusher{}
	router.RegisterNode("node-a", static)
	router.UpsertDiscoveredNode("node-a", "gateway-a:9091")

	_, err := router.PushMessageToNode(context.Background(), "node-a", &gwpb.PushMessageReq{})
	require.NoError(t, err)
	require.Equal(t, 1, created["gateway-a:9091"].calls)
	require.Zero(t, static.calls, "a discovered entry must win over the static one")
}

func TestGatewayRouterDiscoveredNodeLifecycle(t *testing.T) {
	router, created := newDiscoveryRouter(t)

	router.UpsertDiscoveredNode("node-a", "gateway-a:9091")
	router.UpsertDiscoveredNode("node-a", "gateway-a:9091")
	require.Len(t, created, 1, "an unchanged address must keep its client")

	router.UpsertDiscoveredNode("node-a", "gateway-a:9092")
	require.Equal(t, 1, created["gateway-a:9091"].closed, "a replaced client must be closed")

	_, err := router.PushTypingToNode(context.Background(), "node-a", &gwpb.PushTypingReq{})
	require.NoError(t, err)
	require.Equal(t, 1, created["gateway-a:9092"].calls)

	router.RemoveDiscoveredNode("node-a")
	require.Equal(t, 1, created["gateway-a:9092"].closed)

	_, err = router.PushTypingToNode(context.Background(), "node-a", &gwpb.PushTypingReq{})
	require.ErrorIs(t, err, errNoGatewayClient)
}

func TestGatewayRouterRemoveDiscoveredFallsBackToStatic(t *testing.T) {
	router, _ := newDiscoveryRouter(t)

	static := &fakePusher{}
	router.RegisterNode("node-a", static)
	router.UpsertDiscoveredNode("node-a", "gateway-a:9091")
	router.RemoveDiscoveredNode("node-a")

	_, err := router.PushPresenceToNode(context.Background(), "node-a", &gwpb.PushPresenceReq{})
	require.NoError(t, err)
	require.Equal(t, 1, static.calls)
}

func TestGatewayRouterCloseClosesDiscoveredClients(t *testing.T) {
	router, created := newDiscoveryRouter(t)

	router.UpsertDiscoveredNode("node-a", "gateway-a:9091")
	router.UpsertDiscoveredNode("node-b", "gateway-b:9091")

	require.NoError(t, router.Close())
	require.Equal(t, 1, created["gateway-a:9091"].closed)
	require.Equal(t, 1, created["gateway-b:9091"].closed)
}
