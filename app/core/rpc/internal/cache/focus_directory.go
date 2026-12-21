package cache

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/redis/go-redis/v9"
)

// defaultFanoutDecisionTTL bounds how long the per-message fan-out decision is
// memoized. Both consumers process the same message within seconds; the TTL
// only guards against a consumer that stalls for a long time.
const defaultFanoutDecisionTTL = 5 * time.Minute

// FocusFanoutMode is the delivery mode chosen for one group message.
type FocusFanoutMode int

const (
	FocusFanoutUnset FocusFanoutMode = iota
	// FocusFanoutWrite pushes the full message body to online members.
	FocusFanoutWrite
	// FocusFanoutCursor pushes only a timeline cursor; clients pull the body.
	FocusFanoutCursor
)

// FocusDirectory reads the gateway-written focus state to choose the delivery
// mode of a group message. The decision is computed and memoized per message in
// Redis, so the delivery consumer and the timeline consumer always observe the
// same mode even when the active focus count changes between their runs.
type FocusDirectory interface {
	ResolveGroupFanout(ctx context.Context, messageID, conversationID int64, focusThreshold int) (FocusFanoutMode, int, error)
}

// RedisFocusDirectory implements FocusDirectory over the gateway focus index.
type RedisFocusDirectory struct {
	rds         redis.UniversalClient
	now         func() time.Time
	decisionTTL time.Duration
}

// NewRedisFocusDirectory returns nil when Redis is not configured so callers
// can fall back to the member-count threshold.
func NewRedisFocusDirectory(rds redis.UniversalClient) *RedisFocusDirectory {
	if rds == nil {
		return nil
	}

	return &RedisFocusDirectory{rds: rds, now: time.Now, decisionTTL: defaultFanoutDecisionTTL}
}

func fanoutDecisionKey(messageID int64) string {
	return fmt.Sprintf("aim:fanout_mode:%d", messageID)
}

// resolveGroupFanoutScript computes the mode once per message: the first
// consumer counts active focus devices (scores at or after now) and caches the
// result; the other consumer reads the cached value. It returns "w:<count>" for
// write fan-out or "c:<count>" for cursor pushes.
var resolveGroupFanoutScript = redis.NewScript(`
local cached = redis.call('GET', KEYS[1])
if cached then
  return cached
end
local count = redis.call('ZCOUNT', KEYS[2], ARGV[1], '+inf')
local mode = 'w'
if count >= tonumber(ARGV[2]) then
  mode = 'c'
end
local value = mode .. ':' .. count
redis.call('SET', KEYS[1], value, 'EX', tonumber(ARGV[3]))
return value
`)

// ResolveGroupFanout returns the delivery mode for messageID together with the
// active focus count used to decide it. A cached decision never re-counts.
func (d *RedisFocusDirectory) ResolveGroupFanout(ctx context.Context, messageID, conversationID int64, focusThreshold int) (FocusFanoutMode, int, error) {
	if d == nil || d.rds == nil {
		return FocusFanoutUnset, 0, fmt.Errorf("focus directory: redis is not configured")
	}
	if messageID <= 0 || conversationID <= 0 {
		return FocusFanoutUnset, 0, fmt.Errorf("focus directory: message_id and conversation_id must be positive")
	}
	if focusThreshold <= 0 {
		return FocusFanoutUnset, 0, fmt.Errorf("focus directory: focus threshold must be positive")
	}

	now := time.Now
	if d.now != nil {
		now = d.now
	}
	ttl := d.decisionTTL
	if ttl <= 0 {
		ttl = defaultFanoutDecisionTTL
	}
	ttlSeconds := int(ttl / time.Second)
	if ttlSeconds <= 0 {
		ttlSeconds = 1
	}

	raw, err := resolveGroupFanoutScript.Run(ctx, d.rds,
		[]string{fanoutDecisionKey(messageID), sharedcache.ConversationFocusKey(conversationID)},
		now().UnixMilli(), focusThreshold, ttlSeconds).Text()
	if err != nil {
		return FocusFanoutUnset, 0, fmt.Errorf("resolve group fanout message %d conversation %d: %w", messageID, conversationID, err)
	}

	mode, count, err := parseFanoutDecision(raw)
	if err != nil {
		return FocusFanoutUnset, 0, fmt.Errorf("resolve group fanout message %d conversation %d: %w", messageID, conversationID, err)
	}

	return mode, count, nil
}

func parseFanoutDecision(raw string) (FocusFanoutMode, int, error) {
	modePart, countPart, ok := strings.Cut(raw, ":")
	if !ok {
		return FocusFanoutUnset, 0, fmt.Errorf("unexpected fanout decision %q", raw)
	}
	count, err := strconv.Atoi(countPart)
	if err != nil {
		return FocusFanoutUnset, 0, fmt.Errorf("unexpected fanout decision count %q: %w", countPart, err)
	}

	switch modePart {
	case "w":
		return FocusFanoutWrite, count, nil
	case "c":
		return FocusFanoutCursor, count, nil
	default:
		return FocusFanoutUnset, 0, fmt.Errorf("unexpected fanout decision mode %q", modePart)
	}
}
