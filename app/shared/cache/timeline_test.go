package cache

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newTestWindow(t *testing.T, maxEntries int) (*miniredis.Miniredis, *TimelineWindow) {
	t.Helper()

	mr, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(mr.Close)

	rds := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rds.Close() })

	return mr, NewTimelineWindow(rds, "test:timeline", maxEntries, time.Minute)
}

func TestTimelineWindowPutAndRange(t *testing.T) {
	_, window := newTestWindow(t, 10)
	ctx := context.Background()

	require.NoError(t, window.Put(ctx, 7, 1, "101", `{"id":101}`))
	require.NoError(t, window.Put(ctx, 7, 2, "102", `{"id":102}`))
	require.NoError(t, window.Put(ctx, 7, 3, "103", `{"id":103}`))
	require.NoError(t, window.Put(ctx, 8, 1, "201", `{"id":201}`))

	items, newest, err := window.Range(ctx, 7, 0, 10)
	require.NoError(t, err)
	require.Len(t, items, 3)
	require.Equal(t, int64(3), newest)
	require.Equal(t, int64(1), items[0].Seq)
	require.Equal(t, "101", items[0].ID)
	require.Equal(t, `{"id":103}`, items[2].Payload)

	items, _, err = window.Range(ctx, 7, 1, 10)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, int64(2), items[0].Seq)

	items, _, err = window.Range(ctx, 8, 0, 10)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "201", items[0].ID)
}

func TestTimelineWindowRangeRespectsLimit(t *testing.T) {
	_, window := newTestWindow(t, 10)
	ctx := context.Background()

	for i := 1; i <= 5; i++ {
		require.NoError(t, window.Put(ctx, 1, int64(i), string(rune('0'+i)), `{}`))
	}

	items, _, err := window.Range(ctx, 1, 0, 2)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, int64(1), items[0].Seq)
	require.Equal(t, int64(2), items[1].Seq)
}

func TestTimelineWindowTrimsOldestEntries(t *testing.T) {
	_, window := newTestWindow(t, 3)
	ctx := context.Background()

	for i := 1; i <= 5; i++ {
		require.NoError(t, window.Put(ctx, 1, int64(i), string(rune('0'+i)), `{"n":`+string(rune('0'+i))+`}`))
	}

	items, newest, err := window.Range(ctx, 1, 0, 10)
	require.NoError(t, err)
	require.Len(t, items, 3, "the window keeps the newest entries only")
	require.Equal(t, int64(5), newest)
	require.Equal(t, int64(3), items[0].Seq)
	require.Equal(t, int64(5), items[2].Seq)
}

func TestTimelineWindowRedeliveryKeepsFirstPayload(t *testing.T) {
	_, window := newTestWindow(t, 10)
	ctx := context.Background()

	require.NoError(t, window.Put(ctx, 1, 1, "101", `{"created_at":1}`))
	require.NoError(t, window.Put(ctx, 1, 1, "101", `{"created_at":2}`))

	items, _, err := window.Range(ctx, 1, 0, 10)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, `{"created_at":1}`, items[0].Payload)
}

func TestTimelineWindowMissingPayloadIsNotFound(t *testing.T) {
	mr, window := newTestWindow(t, 10)
	ctx := context.Background()

	require.NoError(t, window.Put(ctx, 1, 1, "101", `{"id":101}`))
	// The payload hash expires before the index does.
	mr.Del(window.payloadKey(1))

	_, _, err := window.Range(ctx, 1, 0, 10)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestTimelineWindowDirtyMarker(t *testing.T) {
	_, window := newTestWindow(t, 10)
	ctx := context.Background()

	dirty, err := window.IsDirty(ctx, 1)
	require.NoError(t, err)
	require.False(t, dirty)

	require.NoError(t, window.MarkDirty(ctx, 1))

	dirty, err = window.IsDirty(ctx, 1)
	require.NoError(t, err)
	require.True(t, dirty)

	dirty, err = window.IsDirty(ctx, 2)
	require.NoError(t, err)
	require.False(t, dirty, "the marker belongs to one conversation")
}

func TestTimelineWindowNilClientIsDisabled(t *testing.T) {
	window := NewTimelineWindow(nil, "", 0, 0)
	ctx := context.Background()

	require.NoError(t, window.Put(ctx, 1, 1, "101", "{}"))

	items, newest, err := window.Range(ctx, 1, 0, 10)
	require.NoError(t, err)
	require.Empty(t, items)
	require.Zero(t, newest)

	dirty, err := window.IsDirty(ctx, 1)
	require.NoError(t, err)
	require.False(t, dirty)
}

func TestTimelineWindowHighWaterMark(t *testing.T) {
	_, window := newTestWindow(t, 10)
	ctx := context.Background()

	_, err := window.Latest(ctx, 1)
	require.ErrorIs(t, err, ErrNotFound)

	require.NoError(t, window.SetLatest(ctx, 1, 5))
	latest, err := window.Latest(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, int64(5), latest)

	require.NoError(t, window.SetLatest(ctx, 1, 3))
	latest, err = window.Latest(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, int64(5), latest, "a stale writer never moves the high-water mark backwards")

	require.NoError(t, window.SetLatest(ctx, 1, 7))
	latest, err = window.Latest(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, int64(7), latest)
}

func TestTimelineWindowNilClientHighWaterIsNotFound(t *testing.T) {
	window := NewTimelineWindow(nil, "", 0, 0)
	ctx := context.Background()

	require.NoError(t, window.SetLatest(ctx, 1, 5))

	_, err := window.Latest(ctx, 1)
	require.ErrorIs(t, err, ErrNotFound)
}
