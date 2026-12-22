package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/tracing"
)

// fallbackEventID keeps event ids monotonic when a caller opted out of a
// Snowflake generator (unit tests, minimal wiring).
var fallbackEventID atomic.Int64

func init() {
	fallbackEventID.Store(time.Now().UnixNano())
}

func nextSearchEventID(gen IDGenerator) int64 {
	if gen != nil {
		if id, err := gen.NextID(); err == nil && id > 0 {
			return id
		}
	}
	return fallbackEventID.Add(1)
}

// newSearchSourceEvent builds one versioned source change event.
func newSearchSourceEvent(gen IDGenerator, sourceType, sourceID, op string, eventID int64) events.SearchSourceChangedEvent {
	if eventID <= 0 {
		eventID = nextSearchEventID(gen)
	}
	return events.SearchSourceChangedEvent{
		EventID:    eventID,
		Op:         op,
		SourceType: sourceType,
		SourceID:   sourceID,
		OccurredAt: time.Now().UnixMilli(),
	}
}

func pairSourceID(ownerID, peerID int64) string {
	return strconv.FormatInt(ownerID, 10) + ":" + strconv.FormatInt(peerID, 10)
}

func numericSourceID(id int64) string {
	return strconv.FormatInt(id, 10)
}

// buildSearchEventMessages turns source change events into transactional
// RocketMQ messages. The body carries only the source reference and operation;
// no business text ever travels on this topic.
func BuildSearchEventMessages(ctx context.Context, topic string, evts []events.SearchSourceChangedEvent) ([]rocketmq.TransactionalMessage, error) {
	if topic == "" {
		return nil, fmt.Errorf("search source event topic is not configured")
	}
	out := make([]rocketmq.TransactionalMessage, 0, len(evts))
	trace := tracing.InjectTraceContext(ctx)
	for _, evt := range evts {
		if evt.EventID <= 0 || evt.SourceType == "" || evt.SourceID == "" || evt.Op == "" {
			return nil, fmt.Errorf("incomplete search source event")
		}
		evt.TraceContextFields = trace
		body, err := json.Marshal(evt)
		if err != nil {
			return nil, err
		}
		out = append(out, rocketmq.TransactionalMessage{
			Topic:    topic,
			EventUID: "search.source:" + strconv.FormatInt(evt.EventID, 10),
			Key:      evt.SourceID,
			Body:     body,
		})
	}
	return out, nil
}
