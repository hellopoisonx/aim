// Command search-backfill backfills historical sources into aim_search.
//
// It is a standalone, repeatable process: it reads batches through logic's
// SearchProjectionService and writes them with ON CONFLICT DO NOTHING, so it
// never overwrites a newer real-time document or tombstone. It is not a startup
// dependency of the gateway or search service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"time"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/search/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/search/rpc/service"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
	sharedrpc "github.com/hellopoisonx/aim/app/shared/rpc"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/zrpc"
)

type backfillConfig struct {
	Postgres backfillPostgres
	LogicRpc zrpc.RpcClientConf
	Backfill backfillLimits
}

type backfillPostgres struct {
	DataSource string
}

type backfillLimits struct {
	BatchSize  int
	IntervalMs int
}

var configFile = flag.String("f", "etc/search.yaml", "the config file")

var allSourceTypes = []string{
	events.SearchSourceUser,
	events.SearchSourceFriend,
	events.SearchSourceConversation,
	events.SearchSourceMessage,
	events.SearchSourceFriendApplication,
}

func main() {
	source := flag.String("source", "", "only backfill one source type (user/friend/conversation/message/friend_application)")
	flag.Parse()

	var c backfillConfig
	conf.MustLoad(*configFile, &c)
	ctx := context.Background()

	db, err := gormdb.Open(c.Postgres.DataSource)
	if err != nil {
		logc.Must(fmt.Errorf("search-backfill requires Postgres: %w", err))
	}
	defer func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	}()

	logicClient := sharedrpc.DialOptional(ctx, "LogicRpc", c.LogicRpc)
	if logicClient == nil {
		logc.Must(errors.New("search-backfill requires LogicRpc to be configured"))
	}
	defer func() {
		if conn := logicClient.Conn(); conn != nil {
			_ = conn.Close()
		}
	}()
	projectionClient := logicpb.NewSearchProjectionServiceClient(logicClient.Conn())
	store := dao.New(db)
	indexer := service.NewIndexService(store, service.NewTextCleaner(), projectionClient)

	sources := allSourceTypes
	if *source != "" {
		if !slices.Contains(allSourceTypes, *source) {
			logc.Must(fmt.Errorf("unknown source type %q", *source))
		}
		sources = []string{*source}
	}

	intervalMs := c.Backfill.IntervalMs
	if intervalMs == 0 {
		intervalMs = 1000
	}
	interval := time.Duration(intervalMs) * time.Millisecond
	if intervalMs < 0 {
		interval = 0
	}
	if err := runBackfill(ctx, projectionClient, indexer, sources, c.Backfill.BatchSize, interval, time.Sleep); err != nil {
		logc.Must(err)
	}
	logc.Infof(ctx, "search backfill completed for %v", sources)
}

type backfillIndexer interface {
	BackfillProjection(ctx context.Context, p *logicpb.SearchProjection) error
}

type sleepFunc func(time.Duration)

func runBackfill(ctx context.Context, client logicpb.SearchProjectionServiceClient, indexer backfillIndexer, sources []string, batchSize int, interval time.Duration, sleep sleepFunc) error {
	if client == nil || indexer == nil {
		return errors.New("search-backfill requires projection client and indexer")
	}
	if batchSize <= 0 {
		batchSize = 200
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	for _, sourceType := range sources {
		cursor := ""
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			resp, err := client.ListSearchProjections(ctx, &logicpb.ListSearchProjectionsReq{
				SourceType: sourceType,
				Cursor:     cursor,
				Limit:      int32(batchSize),
			})
			if err != nil {
				return fmt.Errorf("list projections %s cursor=%q: %w", sourceType, cursor, err)
			}
			for _, projection := range resp.GetProjections() {
				if err := indexer.BackfillProjection(ctx, projection); err != nil {
					return fmt.Errorf("write projection %s:%s: %w", projection.GetSourceType(), projection.GetSourceId(), err)
				}
			}
			if !resp.GetHasMore() || len(resp.GetProjections()) == 0 {
				break
			}
			cursor = resp.GetNextCursor()
			if interval > 0 {
				if err := sleepContext(ctx, interval, sleep); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func sleepContext(ctx context.Context, d time.Duration, sleep sleepFunc) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sleep(d)
	return ctx.Err()
}
