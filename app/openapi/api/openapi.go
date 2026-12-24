// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/config"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/handler"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/httperr"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/mqs"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/web"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/proc"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/rest"
)

var configFile = flag.String("f", "etc/openapi.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c)
	c.ApplyEnv(os.Getenv)

	httperr.Register()
	server := rest.MustNewServer(c.RestConf)
	defer server.Stop()

	ctx := svc.NewServiceContext(c)
	defer ctx.Close()
	proc.AddWrapUpListener(ctx.Close)

	handler.RegisterHandlers(server, ctx)
	console := web.Handler()
	for _, path := range []string{"/", "/index.html", "/app.js", "/styles.css"} {
		server.AddRoute(rest.Route{Method: http.MethodGet, Path: path, Handler: console.ServeHTTP})
	}
	server.AddRoute(rest.Route{
		Method: http.MethodGet,
		Path:   "/healthz",
		Handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		},
	})

	group := service.NewServiceGroup()
	group.Add(server)
	for _, consumer := range mqs.Consumers(context.Background(), ctx) {
		group.Add(consumer)
	}
	defer group.Stop()

	fmt.Printf("Starting AIM OpenAPI server at %s:%d (console: http://127.0.0.1:%d/)...\n", c.Host, c.Port, c.Port)
	group.Start()
}
