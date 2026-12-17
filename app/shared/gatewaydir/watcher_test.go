package gatewaydir

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

type fakeWatchClient struct {
	response *clientv3.GetResponse
	getErr   error
	channel  clientv3.WatchChan
}

func (f *fakeWatchClient) Get(_ context.Context, _ string, _ ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}

	return f.response, nil
}

func (f *fakeWatchClient) Watch(_ context.Context, _ string, _ ...clientv3.OpOption) clientv3.WatchChan {
	return f.channel
}

func keyValue(key, value string) *mvccpb.KeyValue {
	return &mvccpb.KeyValue{Key: []byte(key), Value: []byte(value)}
}

func TestWatchDisabledWithoutHosts(t *testing.T) {
	t.Parallel()

	called := false
	require.NoError(t, Watch(context.Background(), Conf{}, func(string, string) { called = true }, func(string) { called = true }))
	require.False(t, called)
}

func TestWatchReplaysExistingEntriesAndFollowsEvents(t *testing.T) {
	t.Parallel()

	channel := make(chan clientv3.WatchResponse, 2)
	channel <- clientv3.WatchResponse{Events: []*clientv3.Event{
		{Type: clientv3.EventTypePut, Kv: keyValue("aim/gateway/nodes/gw-2", "gateway-2:9091")},
		{Type: clientv3.EventTypeDelete, Kv: keyValue("aim/gateway/nodes/gw-1", "")},
		{Type: clientv3.EventTypePut, Kv: keyValue("aim/other/gw-3", "gateway-3:9091")},
	}}
	close(channel)

	client := &fakeWatchClient{
		response: &clientv3.GetResponse{
			Header: &etcdserverpb.ResponseHeader{Revision: 7},
			Kvs:    []*mvccpb.KeyValue{keyValue("aim/gateway/nodes/gw-1", "gateway-1:9091")},
		},
		channel: channel,
	}

	type entry struct {
		nodeID string
		addr   string
	}

	var puts []entry

	var deleted []string

	err := watch(context.Background(), client, Conf{}, func(nodeID, addr string) {
		puts = append(puts, entry{nodeID: nodeID, addr: addr})
	}, func(nodeID string) {
		deleted = append(deleted, nodeID)
	})
	require.Error(t, err, "a closed watch channel is a failure the caller retries")

	require.Equal(t, []entry{{nodeID: "gw-1", addr: "gateway-1:9091"}, {nodeID: "gw-2", addr: "gateway-2:9091"}}, puts)
	require.Equal(t, []string{"gw-1"}, deleted)
}

func TestWatchReportsListFailure(t *testing.T) {
	t.Parallel()

	client := &fakeWatchClient{getErr: errors.New("etcd unavailable")}

	err := watch(context.Background(), client, Conf{}, func(string, string) {}, func(string) {})
	require.ErrorIs(t, err, client.getErr)
}

func TestWatchReportsClosedChannel(t *testing.T) {
	t.Parallel()

	channel := make(chan clientv3.WatchResponse)
	close(channel)

	client := &fakeWatchClient{
		response: &clientv3.GetResponse{Header: &etcdserverpb.ResponseHeader{Revision: 1}},
		channel:  channel,
	}

	require.Error(t, watch(context.Background(), client, Conf{}, func(string, string) {}, func(string) {}))
}

func TestWatchReturnsContextError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	channel := make(chan clientv3.WatchResponse)
	close(channel)

	client := &fakeWatchClient{
		response: &clientv3.GetResponse{Header: &etcdserverpb.ResponseHeader{Revision: 1}},
		channel:  channel,
	}

	require.ErrorIs(t, watch(ctx, client, Conf{}, func(string, string) {}, func(string) {}), context.Canceled)
}

func TestWatchReportsCompactedWatch(t *testing.T) {
	t.Parallel()

	channel := make(chan clientv3.WatchResponse, 1)
	channel <- clientv3.WatchResponse{CompactRevision: 5}
	close(channel)

	client := &fakeWatchClient{
		response: &clientv3.GetResponse{Header: &etcdserverpb.ResponseHeader{Revision: 1}},
		channel:  channel,
	}

	require.Error(t, watch(context.Background(), client, Conf{}, func(string, string) {}, func(string) {}))
}
