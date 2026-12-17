package rpc

import (
	"context"

	"github.com/hellopoisonx/aim/app/shared/gatewaydir"

	"github.com/zeromicro/go-zero/core/logx"
)

// GatewayDirectory keeps the router's discovered nodes in sync with the etcd
// node directory. A nil *GatewayDirectory is a valid no-op service, which is
// how an unconfigured directory is represented.
type GatewayDirectory struct {
	conf   gatewaydir.Conf
	router *GatewayRouter
	cancel context.CancelFunc
	done   chan struct{}
}

// NewGatewayDirectory returns the watcher service, or nil when conf has no
// etcd hosts.
func NewGatewayDirectory(conf gatewaydir.Conf, router *GatewayRouter) *GatewayDirectory {
	if !conf.IsConfigured() || router == nil {
		return nil
	}

	return &GatewayDirectory{conf: conf, router: router, done: make(chan struct{})}
}

// Start follows the directory until Stop is called.
func (d *GatewayDirectory) Start() {
	if d == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel

	defer close(d.done)

	if err := gatewaydir.Watch(ctx, d.conf, d.router.UpsertDiscoveredNode, d.router.RemoveDiscoveredNode); err != nil && ctx.Err() == nil {
		logx.WithContext(ctx).Errorf("gateway node directory stopped: %v", err)
	}
}

// Stop ends the watch and waits for Start to return.
func (d *GatewayDirectory) Stop() {
	if d == nil || d.cancel == nil {
		return
	}

	d.cancel()
	<-d.done
}
