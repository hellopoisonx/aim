package gatewaydir

import (
	"context"
	"fmt"
	"time"

	"github.com/zeromicro/go-zero/core/logx"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// watchClient is the etcd surface the subscriber reads through, narrowed so
// tests can substitute a fake.
type watchClient interface {
	Get(ctx context.Context, key string, opts ...clientv3.OpOption) (*clientv3.GetResponse, error)
	Watch(ctx context.Context, key string, opts ...clientv3.OpOption) clientv3.WatchChan
}

// Watch keeps onPut and onDelete in sync with the directory until ctx is done.
//
// Every pass replays the entries that already exist before following the
// prefix, so onPut is idempotent: subscribers must treat a repeated node ID as
// an upsert. A dial, list or watch failure is retried, which also covers the
// revision compaction that invalidates a running watch.
//
// Watch returns ctx.Err() when ctx is done.
func Watch(ctx context.Context, conf Conf, onPut func(nodeID, addr string), onDelete func(nodeID string)) error {
	if !conf.IsConfigured() {
		return nil
	}

	for {
		err := watchOnce(ctx, conf, onPut, onDelete)
		if ctx.Err() != nil {
			return ctx.Err()
		}

		logx.WithContext(ctx).Errorf("gatewaydir: watching %s failed: %v", conf.prefix(), err)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryDelay):
		}
	}
}

func watchOnce(ctx context.Context, conf Conf, onPut func(nodeID, addr string), onDelete func(nodeID string)) error {
	client, err := clientv3.New(clientv3.Config{Endpoints: conf.Hosts, DialTimeout: dialTimeout})
	if err != nil {
		return fmt.Errorf("gatewaydir: dial etcd %v: %w", conf.Hosts, err)
	}

	defer func() { _ = client.Close() }()

	return watch(ctx, client, conf, onPut, onDelete)
}

func watch(ctx context.Context, client watchClient, conf Conf, onPut func(nodeID, addr string), onDelete func(nodeID string)) error {
	resp, err := client.Get(ctx, conf.prefix(), clientv3.WithPrefix())
	if err != nil {
		return fmt.Errorf("gatewaydir: list %s: %w", conf.prefix(), err)
	}

	for _, kv := range resp.Kvs {
		if nodeID, ok := conf.NodeID(string(kv.Key)); ok {
			onPut(nodeID, string(kv.Value))
		}
	}

	channel := client.Watch(ctx, conf.prefix(),
		clientv3.WithPrefix(),
		clientv3.WithRev(resp.Header.Revision+1),
	)

	for response := range channel {
		if err := response.Err(); err != nil {
			return fmt.Errorf("gatewaydir: watch %s: %w", conf.prefix(), err)
		}

		for _, event := range response.Events {
			nodeID, ok := conf.NodeID(string(event.Kv.Key))
			if !ok {
				continue
			}

			if event.Type == clientv3.EventTypeDelete {
				onDelete(nodeID)

				continue
			}

			onPut(nodeID, string(event.Kv.Value))
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	return fmt.Errorf("gatewaydir: watch %s closed", conf.prefix())
}
