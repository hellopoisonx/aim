package gatewaydir

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	clientv3 "go.etcd.io/etcd/client/v3"
)

type recordedPut struct {
	key   string
	value string
}

type fakeKV struct {
	mu     sync.Mutex
	puts   []recordedPut
	putErr error
}

func (f *fakeKV) Put(_ context.Context, key, val string, _ ...clientv3.OpOption) (*clientv3.PutResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.putErr != nil {
		return nil, f.putErr
	}

	f.puts = append(f.puts, recordedPut{key: key, value: val})

	return &clientv3.PutResponse{}, nil
}

func (f *fakeKV) recorded() []recordedPut {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]recordedPut(nil), f.puts...)
}

type keepAliveStream struct {
	channel chan *clientv3.LeaseKeepAliveResponse
	once    sync.Once
}

func (s *keepAliveStream) close() {
	s.once.Do(func() { close(s.channel) })
}

type fakeLease struct {
	mu       sync.Mutex
	granted  []clientv3.LeaseID
	revoked  []clientv3.LeaseID
	channels []*keepAliveStream
	grantErr error
}

func (f *fakeLease) Grant(_ context.Context, ttl int64) (*clientv3.LeaseGrantResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.grantErr != nil {
		return nil, f.grantErr
	}

	id := clientv3.LeaseID(len(f.granted) + 1)
	f.granted = append(f.granted, id)

	return &clientv3.LeaseGrantResponse{ID: id, TTL: ttl}, nil
}

func (f *fakeLease) KeepAlive(ctx context.Context, _ clientv3.LeaseID) (<-chan *clientv3.LeaseKeepAliveResponse, error) {
	stream := &keepAliveStream{channel: make(chan *clientv3.LeaseKeepAliveResponse)}

	f.mu.Lock()
	f.channels = append(f.channels, stream)
	f.mu.Unlock()

	go func() {
		<-ctx.Done()
		stream.close()
	}()

	return stream.channel, nil
}

func (f *fakeLease) Revoke(_ context.Context, id clientv3.LeaseID) (*clientv3.LeaseRevokeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.revoked = append(f.revoked, id)

	return &clientv3.LeaseRevokeResponse{}, nil
}

func (f *fakeLease) keepAliveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.channels)
}

func (f *fakeLease) dropKeepAlive(index int) {
	f.mu.Lock()
	stream := f.channels[index]
	f.mu.Unlock()

	stream.close()
}

func (f *fakeLease) snapshot() (granted, revoked []clientv3.LeaseID) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]clientv3.LeaseID(nil), f.granted...), append([]clientv3.LeaseID(nil), f.revoked...)
}

func TestRegisterDisabledWithoutHosts(t *testing.T) {
	t.Parallel()

	registrar, err := Register(context.Background(), Conf{}, "gw-1", "gateway:9091")
	require.NoError(t, err)
	require.Nil(t, registrar)
	require.NoError(t, registrar.Close())
}

func TestRegisterRequiresIdentityAndAddress(t *testing.T) {
	t.Parallel()

	conf := Conf{Hosts: []string{"etcd:2379"}}

	_, err := Register(context.Background(), conf, "", "gateway:9091")
	require.Error(t, err)

	_, err = Register(context.Background(), conf, "gw-1", "")
	require.Error(t, err)
}

func TestRegistrarPublishesAndRevokes(t *testing.T) {
	t.Parallel()

	kv := &fakeKV{}
	lease := &fakeLease{}
	closed := 0

	registrar, err := newRegistrar(context.Background(), Conf{Hosts: []string{"etcd:2379"}}, "gw-1", "gateway:9091", kv, lease, func() error {
		closed++

		return nil
	})
	require.NoError(t, err)

	require.Equal(t, []recordedPut{{key: "aim/gateway/nodes/gw-1", value: "gateway:9091"}}, kv.recorded())

	require.NoError(t, registrar.Close())
	require.NoError(t, registrar.Close(), "a second Close is a no-op")

	granted, revoked := lease.snapshot()
	require.Len(t, granted, 1)
	require.Equal(t, granted, revoked)
	require.Equal(t, 1, closed)
}

func TestRegistrarReportsPublishFailure(t *testing.T) {
	t.Parallel()

	kv := &fakeKV{putErr: errors.New("etcd unavailable")}

	_, err := newRegistrar(context.Background(), Conf{Hosts: []string{"etcd:2379"}}, "gw-1", "gateway:9091", kv, &fakeLease{}, func() error { return nil })
	require.ErrorIs(t, err, kv.putErr)
}

func TestRegistrarRepublishesLostLease(t *testing.T) {
	t.Parallel()

	kv := &fakeKV{}
	lease := &fakeLease{}

	registrar, err := newRegistrar(context.Background(), Conf{Hosts: []string{"etcd:2379"}}, "gw-1", "gateway:9091", kv, lease, func() error { return nil })
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, registrar.Close()) })

	require.Eventually(t, func() bool { return lease.keepAliveCount() == 1 }, 5*time.Second, 10*time.Millisecond)

	lease.dropKeepAlive(0)

	require.Eventually(t, func() bool {
		granted, _ := lease.snapshot()

		return len(granted) == 2 && len(kv.recorded()) == 2
	}, 5*time.Second, 10*time.Millisecond, "a lost lease must be republished")

	require.Equal(t, recordedPut{key: "aim/gateway/nodes/gw-1", value: "gateway:9091"}, kv.recorded()[1])
}
