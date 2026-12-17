// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/config"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/handler"
	wshandler "github.com/hellopoisonx/aim/app/gateway/api/internal/handler/ws"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/httperr"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/mqs"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/ws"
	"github.com/hellopoisonx/aim/app/shared/gatewaydir"
	rpcutil "github.com/hellopoisonx/aim/app/shared/rpc"
	gwpb "github.com/hellopoisonx/aim/shared/proto/gateway/pb"

	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/proc"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
	"google.golang.org/grpc"
)

var configFile = flag.String("f", "etc/gateway-api.yaml", "the config file")

// drainTimeout controls how long clients have to reconnect after the gateway
// announces a planned shutdown.
const drainTimeout = 5 * time.Second

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c)
	c.ApplyEnv(os.Getenv)

	ctx := svc.NewServiceContext(c)
	defer ctx.Close()

	// Start presence reaper for stale connection and token-refresh grace detection.
	ctx.StartPresenceReaper()

	// Connect the RocketMQ producer used by presence/typing/read-receipt pushes.
	ctx.StartEventProducer()

	// Install the shared JSON envelope before any route is served.
	httperr.Register()

	restServer := rest.MustNewServer(c.RestConf, corsOptions(c.Cors)...)
	defer restServer.Stop()

	handler.RegisterHandlers(restServer, ctx)
	wsHandler := wshandler.NewWsHandler(ctx, ctx.WsManager)
	restServer.AddRoute(rest.Route{Method: http.MethodGet, Path: "/ws", Handler: wsHandler.ServeWS})

	gatewayServer := ws.NewGatewayServer(ctx.WsManager)
	rpcServer := zrpc.MustNewServer(c.GatewayRpc, func(grpcServer *grpc.Server) {
		gwpb.RegisterGatewayServiceServer(grpcServer, gatewayServer)
	})
	rpcServer.AddUnaryInterceptors(rpcutil.UnaryErrorInterceptor())
	defer rpcServer.Stop()

	// Notify connected clients to reconnect before shutdown so they can fail
	// over to another gateway node within the drain window.
	proc.AddShutdownListener(func() {
		drainCtx, cancel := context.WithTimeout(context.Background(), drainTimeout+2*time.Second)
		defer cancel()

		if _, err := gatewayServer.DrainNotify(drainCtx, &gwpb.DrainNotifyReq{
			DrainTimeoutMs: drainTimeout.Milliseconds(),
			GatewayNodeId:  c.GatewayNodeID,
		}); err != nil {
			logc.Errorf(drainCtx, "drain notify failed: %v", err)
		}
	})

	group := service.NewServiceGroup()
	group.Add(restServer)

	group.Add(rpcServer)

	for _, consumer := range mqs.Consumers(context.Background(), ctx) {
		group.Add(consumer)
	}

	defer group.Stop()

	if c.GatewayNodeRegistry.IsConfigured() {
		advertiseAddr, derived, err := c.AdvertiseAddr()
		logc.Must(err)

		if derived {
			logc.Alert(context.Background(), fmt.Sprintf("gateway advertise address is not configured; publishing derived %s, set %s or GatewayAdvertiseAddr when running more than one node", advertiseAddr, config.AdvertiseAddrEnvVar))
		}

		registrar, err := gatewaydir.Register(context.Background(), c.GatewayNodeRegistry, c.GatewayNodeID, advertiseAddr)
		logc.Must(err)
		defer func() { _ = registrar.Close() }()

		logc.Infof(context.Background(), "gateway node %s published at %s", c.GatewayNodeID, advertiseAddr)
	}
	fmt.Printf("Starting REST server at %s:%d and GatewayService RPC server at %s...\n", c.Host, c.Port, c.GatewayRpc.ListenOn)
	group.Start()
}

// corsOptions builds rest.RunOption list from CorsConf.
func corsOptions(corsConf config.CorsConf) []rest.RunOption {
	if !corsConf.Enabled {
		return nil
	}
	if len(corsConf.Origins) == 0 {
		return []rest.RunOption{rest.WithCors("*")}
	}
	return []rest.RunOption{rest.WithCors(corsConf.Origins...)}
}
