package main

import (
	"context"
	"flag"

	"github.com/hellopoisonx/aim/app/search/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/search/rpc/internal/mqs"
	searchservice "github.com/hellopoisonx/aim/app/search/rpc/internal/server/searchservice"
	"github.com/hellopoisonx/aim/app/search/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/search/rpc/pb"
	rpcutil "github.com/hellopoisonx/aim/app/shared/rpc"

	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logc"
	"google.golang.org/grpc"
)

var configFile = flag.String("f", "etc/search.yaml", "the config file")

func main() {
	flag.Parse()
	var c config.Config
	conf.MustLoad(*configFile, &c)
	applyDefaults(&c)

	ctx := context.Background()
	svcCtx := svc.NewServiceContext(c)
	defer svcCtx.Close()

	rpcutil.Run(c.RpcServerConf, func(grpcServer *grpc.Server) {
		pb.RegisterSearchServiceServer(grpcServer, searchservice.NewSearchServiceServer(svcCtx))
	}, mqs.Consumers(ctx, svcCtx))
}

func applyDefaults(c *config.Config) {
	if c.Name == "" {
		c.Name = "search.rpc"
	}
	if c.ListenOn == "" {
		c.ListenOn = "0.0.0.0:8083"
	}
	if c.Telemetry.Name == "" {
		c.Telemetry.Name = c.Name
	}
	if c.Postgres.DataSource == "" {
		logc.Must(configErr("search service requires Postgres: Postgres.DataSource is empty"))
	}
}

type configError string

func (e configError) Error() string { return string(e) }

func configErr(message string) error { return configError(message) }
