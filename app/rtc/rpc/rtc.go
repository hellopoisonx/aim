package main

import (
	"context"
	"flag"
	"fmt"
	"slices"

	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/zrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"

	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/config"
	rtcserviceServer "github.com/hellopoisonx/aim/app/rtc/rpc/internal/server/rtcservice"
	"github.com/hellopoisonx/aim/app/rtc/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	rpcutil "github.com/hellopoisonx/aim/app/shared/rpc"
)

var configFile = flag.String("f", "etc/rtc.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c)
	applyDefaults(&c)
	svcCtx := svc.NewServiceContext(c)
	defer svcCtx.Close()

	stopReconcile := svcCtx.StartReconciler(context.Background())
	defer stopReconcile()

	server := zrpc.MustNewServer(c.RpcServerConf, func(grpcServer *grpc.Server) {
		pb.RegisterRtcServiceServer(grpcServer, rtcserviceServer.NewRtcServiceServer(svcCtx))
		if c.Mode == service.DevMode || c.Mode == service.TestMode {
			reflection.Register(grpcServer)
		}
	})
	server.AddUnaryInterceptors(rpcutil.UnaryErrorInterceptor())
	defer server.Stop()

	logc.Infof(context.Background(), "Starting rtc.rpc at %s", c.ListenOn)
	fmt.Printf("Starting rpc server at %s...\n", c.ListenOn)
	server.Start()
}

func applyDefaults(c *config.Config) {
	if c.Name == "" {
		c.Name = "rtc.rpc"
	}
	if c.ListenOn == "" {
		c.ListenOn = "0.0.0.0:8086"
	}
	if c.Telemetry.Name == "" {
		c.Telemetry.Name = c.Name
	}
	const webhookMethod = "/rtc.RtcService/HandleWebhook"
	if !slices.Contains(c.Middlewares.StatConf.IgnoreContentMethods, webhookMethod) {
		c.Middlewares.StatConf.IgnoreContentMethods = append(c.Middlewares.StatConf.IgnoreContentMethods, webhookMethod)
	}
}
