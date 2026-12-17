package gatewaydir

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/zeromicro/go-zero/core/logx"
	clientv3 "go.etcd.io/etcd/client/v3"
)

const (
	dialTimeout   = 5 * time.Second
	revokeTimeout = 3 * time.Second
	retryDelay    = time.Second
)

// kvClient is the etcd surface the registrar writes through, narrowed so tests
// can substitute a fake.
type kvClient interface {
	Put(ctx context.Context, key, val string, opts ...clientv3.OpOption) (*clientv3.PutResponse, error)
}

type leaseClient interface {
	Grant(ctx context.Context, ttl int64) (*clientv3.LeaseGrantResponse, error)
	KeepAlive(ctx context.Context, id clientv3.LeaseID) (<-chan *clientv3.LeaseKeepAliveResponse, error)
	Revoke(ctx context.Context, id clientv3.LeaseID) (*clientv3.LeaseRevokeResponse, error)
}

// Registrar publishes one gateway node in the directory and keeps its lease
// alive for as long as the process runs. A nil *Registrar is valid and does
// nothing, which is how an unconfigured directory is represented.
type Registrar struct {
	conf   Conf
	nodeID string
	addr   string

	kv     kvClient
	lease  leaseClient
	closer func() error

	mu      sync.Mutex
	leaseID clientv3.LeaseID

	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// Register publishes nodeID → addr under conf and returns a registrar that
// keeps the entry alive. It returns (nil, nil) when conf has no etcd hosts, so
// callers pass the result straight to Close.
func Register(ctx context.Context, conf Conf, nodeID, addr string) (*Registrar, error) {
	if !conf.IsConfigured() {
		return nil, nil
	}

	if nodeID == "" {
		return nil, errors.New("gatewaydir: node id is required")
	}

	if addr == "" {
		return nil, errors.New("gatewaydir: advertise address is required")
	}

	client, err := clientv3.New(clientv3.Config{Endpoints: conf.Hosts, DialTimeout: dialTimeout})
	if err != nil {
		return nil, fmt.Errorf("gatewaydir: dial etcd %v: %w", conf.Hosts, err)
	}

	registrar, err := newRegistrar(ctx, conf, nodeID, addr, client, client, client.Close)
	if err != nil {
		_ = client.Close()

		return nil, err
	}

	return registrar, nil
}

func newRegistrar(ctx context.Context, conf Conf, nodeID, addr string, kv kvClient, lease leaseClient, closer func() error) (*Registrar, error) {
	registrar := &Registrar{
		conf:   conf,
		nodeID: nodeID,
		addr:   addr,
		kv:     kv,
		lease:  lease,
		closer: closer,
		done:   make(chan struct{}),
	}

	leaseID, err := registrar.publish(ctx)
	if err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	registrar.cancel = cancel
	registrar.leaseID = leaseID

	go registrar.run(runCtx, leaseID)

	return registrar, nil
}

func (r *Registrar) publish(ctx context.Context) (clientv3.LeaseID, error) {
	grant, err := r.lease.Grant(ctx, r.conf.leaseSeconds())
	if err != nil {
		return 0, fmt.Errorf("gatewaydir: grant lease for node %s: %w", r.nodeID, err)
	}

	if _, err := r.kv.Put(ctx, r.conf.Key(r.nodeID), r.addr, clientv3.WithLease(grant.ID)); err != nil {
		return 0, fmt.Errorf("gatewaydir: publish node %s at %s: %w", r.nodeID, r.addr, err)
	}

	return grant.ID, nil
}

// The keepalive channel closes when etcd drops the lease, which is why the
// loop below republishes instead of returning.
func (r *Registrar) run(ctx context.Context, leaseID clientv3.LeaseID) {
	defer close(r.done)

	current := leaseID

	for {
		if ch, err := r.lease.KeepAlive(ctx, current); err == nil {
			for range ch {
			}
		}

		if ctx.Err() != nil {
			return
		}

		logx.WithContext(ctx).Errorf("gatewaydir: lease %x for node %s lost, republishing", current, r.nodeID)

		next, err := r.publish(ctx)
		if err != nil {
			logx.WithContext(ctx).Errorf("gatewaydir: republish node %s failed: %v", r.nodeID, err)

			select {
			case <-ctx.Done():
				return
			case <-time.After(retryDelay):
			}

			continue
		}

		r.mu.Lock()
		r.leaseID = next
		r.mu.Unlock()

		current = next
	}
}

// Close stops the keepalive, revokes the lease so subscribers drop the node
// immediately, and releases the etcd client.
func (r *Registrar) Close() error {
	if r == nil {
		return nil
	}

	r.closeOnce.Do(func() {
		r.cancel()
		<-r.done

		ctx, cancel := context.WithTimeout(context.Background(), revokeTimeout)
		defer cancel()

		r.mu.Lock()
		leaseID := r.leaseID
		r.mu.Unlock()

		if _, err := r.lease.Revoke(ctx, leaseID); err != nil {
			logx.WithContext(ctx).Errorf("gatewaydir: revoke lease for node %s failed: %v", r.nodeID, err)
		}

		r.closeErr = r.closer()
	})

	return r.closeErr
}
