package cache

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestRedisFocusDirectoryResolveGroupFanout(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rds.Close() }()

	dir := NewRedisFocusDirectory(rds)
	dir.now = func() time.Time { return time.UnixMilli(1_700_000_000_000) }
	dir.decisionTTL = 5 * time.Minute

	ctx := context.Background()
	nowMs := dir.now().UnixMilli()
	// One expired focus entry and two active ones.
	require.NoError(t, rds.ZAdd(ctx, "aim:conv_focus:900",
		redis.Z{Score: float64(nowMs - 1), Member: "1:dev-a"},
		redis.Z{Score: float64(nowMs + 60_000), Member: "2:dev-b"},
		redis.Z{Score: float64(nowMs + 60_000), Member: "3:dev-c"},
	).Err())

	mode, count, err := dir.ResolveGroupFanout(ctx, 501, 900, 2)
	require.NoError(t, err)
	require.Equal(t, FocusFanoutCursor, mode)
	require.Equal(t, 2, count, "expired focus entries do not count toward the decision")

	// The decision is memoized per message: dropping the focus count below the
	// threshold does not flip a message that was already decided.
	require.NoError(t, rds.ZRem(ctx, "aim:conv_focus:900", "3:dev-c").Err())
	mode, count, err = dir.ResolveGroupFanout(ctx, 501, 900, 2)
	require.NoError(t, err)
	require.Equal(t, FocusFanoutCursor, mode)
	require.Equal(t, 2, count)
	require.Greater(t, mr.TTL("aim:fanout_mode:501"), time.Duration(0), "decision key carries a TTL")

	// A new message observes the updated count and falls back to write fan-out.
	mode, count, err = dir.ResolveGroupFanout(ctx, 502, 900, 2)
	require.NoError(t, err)
	require.Equal(t, FocusFanoutWrite, mode)
	require.Equal(t, 1, count)
}

func TestRedisFocusDirectoryResolveGroupFanoutWithoutFocusData(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rds.Close() }()

	dir := NewRedisFocusDirectory(rds)
	mode, count, err := dir.ResolveGroupFanout(context.Background(), 601, 901, 50)
	require.NoError(t, err)
	require.Equal(t, FocusFanoutWrite, mode)
	require.Zero(t, count)
}

func TestRedisFocusDirectoryResolveGroupFanoutInvalidInput(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rds.Close() }()

	dir := NewRedisFocusDirectory(rds)
	ctx := context.Background()

	_, _, err = dir.ResolveGroupFanout(ctx, 0, 900, 50)
	require.Error(t, err)
	_, _, err = dir.ResolveGroupFanout(ctx, 1, 0, 50)
	require.Error(t, err)
	_, _, err = dir.ResolveGroupFanout(ctx, 1, 900, 0)
	require.Error(t, err)

	var nilDir *RedisFocusDirectory
	_, _, err = nilDir.ResolveGroupFanout(ctx, 1, 900, 50)
	require.Error(t, err)
}

func TestRedisFocusDirectoryResolveGroupFanoutRedisDown(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	rds := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	defer func() { _ = rds.Close() }()
	mr.Close()

	dir := NewRedisFocusDirectory(rds)
	_, _, err = dir.ResolveGroupFanout(context.Background(), 1, 900, 50)
	require.Error(t, err)
}

func TestParseFanoutDecisionRejectsMalformedValues(t *testing.T) {
	_, _, err := parseFanoutDecision("w")
	require.Error(t, err)
	_, _, err = parseFanoutDecision("w:abc")
	require.Error(t, err)
	_, _, err = parseFanoutDecision("x:2")
	require.Error(t, err)
}
