package events

import "github.com/hellopoisonx/aim/app/shared/tracing"

// TopicTimelineEvents carries one event per archived group message. logic
// publishes it after the archive transaction commits, and core decides per
// event whether the conversation is large enough to push a cursor instead of
// the full body.
//
// It is a NORMAL topic: every event names the exact seq it archived, so
// consumers do not need ordering to build a correct cursor.
const TopicTimelineEvents = "aim-timeline-events"

// TimelineEvent reports that a group message now has a timeline position.
//
// Seq is the per-conversation seq allocated in the same transaction as the
// message INSERT (conversations.last_seq after the bump). It is the value core
// puts in PushEvent.TimelineCursor and clients pass back as after_cursor.
type TimelineEvent struct {
	tracing.TraceContextFields

	ConversationID int64  `json:"conversation_id"`
	Seq            int64  `json:"seq"`
	MessageID      int64  `json:"message_id"`
	SenderID       int64  `json:"sender_id"`
	MessageType    string `json:"message_type"`
	SentAt         int64  `json:"sent_at"`
	// DeviceID is the sending device. Gateway skips it when fanning the cursor
	// out, exactly as it does for full-body pushes.
	DeviceID string `json:"device_id"`
}
