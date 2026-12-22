package main

import (
	"context"
	"errors"
	"testing"
	"time"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/stretchr/testify/require"
	"github.com/zeromicro/go-zero/core/conf"
	"google.golang.org/grpc"
)

type fakeBackfillClient struct {
	pages   map[string][]*logicpb.ListSearchProjectionsResp
	err     error
	queries []string
}

func (f *fakeBackfillClient) ListSearchProjections(_ context.Context, in *logicpb.ListSearchProjectionsReq, _ ...grpc.CallOption) (*logicpb.ListSearchProjectionsResp, error) {
	f.queries = append(f.queries, in.GetSourceType()+":"+in.GetCursor())
	if f.err != nil {
		return nil, f.err
	}
	pages := f.pages[in.GetSourceType()]
	if len(pages) == 0 {
		return &logicpb.ListSearchProjectionsResp{}, nil
	}
	page := pages[0]
	f.pages[in.GetSourceType()] = pages[1:]
	return page, nil
}

func (f *fakeBackfillClient) GetSearchProjection(context.Context, *logicpb.GetSearchProjectionReq, ...grpc.CallOption) (*logicpb.GetSearchProjectionResp, error) {
	return &logicpb.GetSearchProjectionResp{}, nil
}

type fakeBackfillIndexer struct {
	written []*logicpb.SearchProjection
	err     error
}

func (f *fakeBackfillIndexer) BackfillProjection(_ context.Context, p *logicpb.SearchProjection) error {
	if f.err != nil {
		return f.err
	}
	f.written = append(f.written, p)
	return nil
}

func TestRunBackfillPaginatesAndSleepsBetweenBatches(t *testing.T) {
	client := &fakeBackfillClient{pages: map[string][]*logicpb.ListSearchProjectionsResp{
		"user": {
			{Projections: []*logicpb.SearchProjection{{SourceType: "user", SourceId: "1"}}, NextCursor: "1", HasMore: true},
			{Projections: []*logicpb.SearchProjection{{SourceType: "user", SourceId: "2"}}, NextCursor: "2", HasMore: false},
		},
	}}
	indexer := &fakeBackfillIndexer{}
	var slept []time.Duration
	err := runBackfill(context.Background(), client, indexer, []string{"user"}, 1, 10*time.Millisecond, func(d time.Duration) {
		slept = append(slept, d)
	})
	require.NoError(t, err)
	require.Len(t, indexer.written, 2)
	require.Equal(t, []string{"user:", "user:1"}, client.queries)
	require.Equal(t, []time.Duration{10 * time.Millisecond}, slept)
}

func TestRunBackfillPropagatesErrors(t *testing.T) {
	indexErr := errors.New("db down")
	client := &fakeBackfillClient{pages: map[string][]*logicpb.ListSearchProjectionsResp{
		"user": {{Projections: []*logicpb.SearchProjection{{SourceType: "user", SourceId: "1"}}}},
	}}
	err := runBackfill(context.Background(), client, &fakeBackfillIndexer{err: indexErr}, []string{"user"}, 10, 0, nil)
	require.ErrorIs(t, err, indexErr)

	listErr := errors.New("logic down")
	err = runBackfill(context.Background(), &fakeBackfillClient{err: listErr}, &fakeBackfillIndexer{}, []string{"user"}, 10, 0, nil)
	require.ErrorIs(t, err, listErr)
}

func TestRunBackfillRequiresDependenciesAndHonorsCancel(t *testing.T) {
	require.Error(t, runBackfill(context.Background(), nil, &fakeBackfillIndexer{}, nil, 1, 0, nil))
	require.Error(t, runBackfill(context.Background(), &fakeBackfillClient{}, nil, nil, 1, 0, nil))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runBackfill(ctx, &fakeBackfillClient{}, &fakeBackfillIndexer{}, []string{"user"}, 1, 0, nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestBackfillConfigLoadsSharedSearchYAML(t *testing.T) {
	var c backfillConfig
	require.NoError(t, conf.Load("../rpc/etc/search.yaml", &c))
	require.Contains(t, c.Postgres.DataSource, "aim_search")
	require.Equal(t, "logic.rpc", c.LogicRpc.Etcd.Key)
	require.Equal(t, 200, c.Backfill.BatchSize)
	require.Equal(t, 1000, c.Backfill.IntervalMs)
}
