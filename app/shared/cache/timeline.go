package cache

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// DefaultTimelineWindowPrefix namespaces the per-conversation windows.
	DefaultTimelineWindowPrefix = "msg:timeline"

	// defaultTimelineWindowEntries bounds how many messages one conversation
	// keeps in its window.
	defaultTimelineWindowEntries = 200

	// defaultTimelineWindowTTL drops a window nobody wrote to for a while.
	defaultTimelineWindowTTL = 10 * time.Minute

	// defaultTimelineDirtyTTL keeps a conversation on the database path after
	// a failed warm, long enough for the client to pull the missing message
	// from PostgreSQL.
	defaultTimelineDirtyTTL = 5 * time.Minute
)

// TimelineWindow keeps the newest messages of one conversation in Redis so a
// large-group client can pull the bodies it was told to pull (a cursor push)
// without hitting PostgreSQL.
//
// The window is two structures per conversation: a sorted set holds the message
// ids scored by their timeline seq, and a hash holds the payload of each id.
// Both are trimmed to the newest entries and share one TTL.
//
// A failed write marks the conversation dirty. The reader skips a dirty
// conversation so a missing window entry can never hide a message that is
// already committed in PostgreSQL.
type TimelineWindow struct {
	rds        redis.UniversalClient
	prefix     string
	maxEntries int
	ttl        time.Duration
	dirtyTTL   time.Duration
}

// TimelineWindowItem is one message read back from a window.
type TimelineWindowItem struct {
	ID      string
	Seq     int64
	Payload string
}

// NewTimelineWindow builds a window over rds. A nil client disables the
// window: every method then reports an empty window instead of failing.
func NewTimelineWindow(rds redis.UniversalClient, prefix string, maxEntries int, ttl time.Duration) *TimelineWindow {
	if prefix == "" {
		prefix = DefaultTimelineWindowPrefix
	}
	if maxEntries <= 0 {
		maxEntries = defaultTimelineWindowEntries
	}
	if ttl <= 0 {
		ttl = defaultTimelineWindowTTL
	}

	return &TimelineWindow{
		rds:        rds,
		prefix:     prefix,
		maxEntries: maxEntries,
		ttl:        ttl,
		dirtyTTL:   defaultTimelineDirtyTTL,
	}
}

func (w *TimelineWindow) enabled() bool {
	return w != nil && w.rds != nil
}

func (w *TimelineWindow) indexKey(conversationID int64) string {
	return fmt.Sprintf("%s:%d", w.prefix, conversationID)
}

func (w *TimelineWindow) payloadKey(conversationID int64) string {
	return fmt.Sprintf("%s:%d:payload", w.prefix, conversationID)
}

func (w *TimelineWindow) dirtyKey(conversationID int64) string {
	return fmt.Sprintf("%s:%d:dirty", w.prefix, conversationID)
}

func (w *TimelineWindow) latestKey(conversationID int64) string {
	return fmt.Sprintf("%s:%d:latest", w.prefix, conversationID)
}

// setLatestScript advances the high-water mark only when the candidate is
// newer, so a stale writer (a database read racing an archive) can never move
// it backwards; the TTL mirrors the window so the mark and the entries expire
// together.
var setLatestScript = redis.NewScript(`
local current = tonumber(redis.call('GET', KEYS[1]) or '0')
local candidate = tonumber(ARGV[1])
if candidate > current then
	redis.call('SET', KEYS[1], ARGV[1])
end
redis.call('EXPIRE', KEYS[1], ARGV[2])
return 1
`)

// Put appends one message to the conversation window.
//
// The payload is written with HSETNX so a broker redelivery keeps the payload
// of the first archive: the row in PostgreSQL keeps its original created_at,
// and the window must not drift away from it.
func (w *TimelineWindow) Put(ctx context.Context, conversationID int64, seq int64, id string, payload string) error {
	if !w.enabled() || id == "" || payload == "" {
		return nil
	}

	index := w.indexKey(conversationID)
	payloads := w.payloadKey(conversationID)

	// The window keeps maxEntries messages: the oldest entries are dropped
	// before the new one is added.
	trimmed, err := w.rds.ZRange(ctx, index, 0, -int64(w.maxEntries)).Result()
	if err != nil {
		return err
	}

	members := make([]any, 0, len(trimmed))
	for _, id := range trimmed {
		members = append(members, id)
	}
	fields := make([]string, 0, len(trimmed))
	fields = append(fields, trimmed...)

	pipe := w.rds.TxPipeline()
	pipe.ZAdd(ctx, index, redis.Z{Score: float64(seq), Member: id})
	pipe.HSetNX(ctx, payloads, id, payload)
	if len(members) > 0 {
		pipe.ZRem(ctx, index, members...)
		pipe.HDel(ctx, payloads, fields...)
	}
	pipe.Expire(ctx, index, w.ttl)
	pipe.Expire(ctx, payloads, w.ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}

	return nil
}

// Range returns the window entries after afterSeq, oldest first, together with
// the newest seq the window knows about.
//
// A missing payload marks the range as incomplete: the caller must fall back
// to the database instead of serving a hole.
func (w *TimelineWindow) Range(ctx context.Context, conversationID int64, afterSeq int64, limit int) ([]TimelineWindowItem, int64, error) {
	if !w.enabled() || limit <= 0 {
		return nil, 0, nil
	}

	index := w.indexKey(conversationID)
	payloads := w.payloadKey(conversationID)

	pipe := w.rds.TxPipeline()
	rows := pipe.ZRangeByScoreWithScores(ctx, index, &redis.ZRangeBy{
		Min:    "(" + strconv.FormatInt(afterSeq, 10),
		Max:    "+inf",
		Offset: 0,
		Count:  int64(limit),
	})
	newest := pipe.ZRevRangeWithScores(ctx, index, 0, 0)
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, 0, err
	}

	var newestSeq int64
	if rows := newest.Val(); len(rows) > 0 {
		newestSeq = int64(rows[0].Score)
	}

	entries := rows.Val()
	if len(entries) == 0 {
		return nil, newestSeq, nil
	}

	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		id, _ := entry.Member.(string)
		ids = append(ids, id)
	}

	values, err := w.rds.HMGet(ctx, payloads, ids...).Result()
	if err != nil {
		return nil, newestSeq, err
	}

	items := make([]TimelineWindowItem, 0, len(entries))
	for i, entry := range entries {
		id, _ := entry.Member.(string)
		raw, ok := values[i].(string)
		if !ok || raw == "" {
			return nil, newestSeq, ErrNotFound
		}

		items = append(items, TimelineWindowItem{
			ID:      id,
			Seq:     int64(entry.Score),
			Payload: raw,
		})
	}

	return items, newestSeq, nil
}

// MarkDirty flags a conversation whose window may be missing messages.
func (w *TimelineWindow) MarkDirty(ctx context.Context, conversationID int64) error {
	if !w.enabled() {
		return nil
	}

	return w.rds.Set(ctx, w.dirtyKey(conversationID), 1, w.dirtyTTL).Err()
}

// IsDirty reports whether the conversation window must not be served.
func (w *TimelineWindow) IsDirty(ctx context.Context, conversationID int64) (bool, error) {
	if !w.enabled() {
		return false, nil
	}

	count, err := w.rds.Exists(ctx, w.dirtyKey(conversationID)).Result()
	if err != nil {
		return false, err
	}

	return count > 0, nil
}

// SetLatest records the conversation's archived high-water seq: the newest
// timeline position that PostgreSQL has committed. It is monotonic, so a stale
// writer can never move it backwards, and it expires with the window.
func (w *TimelineWindow) SetLatest(ctx context.Context, conversationID int64, seq int64) error {
	if !w.enabled() || seq <= 0 {
		return nil
	}

	ttlSeconds := int64(w.ttl / time.Second)
	if ttlSeconds <= 0 {
		ttlSeconds = 1
	}

	return setLatestScript.Run(ctx, w.rds, []string{w.latestKey(conversationID)}, seq, ttlSeconds).Err()
}

// Latest returns the recorded high-water seq, or ErrNotFound when the window
// has no mark yet.
func (w *TimelineWindow) Latest(ctx context.Context, conversationID int64) (int64, error) {
	if !w.enabled() {
		return 0, ErrNotFound
	}

	seq, err := w.rds.Get(ctx, w.latestKey(conversationID)).Int64()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, ErrNotFound
		}

		return 0, err
	}

	return seq, nil
}
