package events

import "github.com/hellopoisonx/aim/app/shared/tracing"

// TopicGatewayPush carries chat message pushes from core to gateway nodes. It
// is a FIFO topic keyed by conversation id, so each conversation stays in
// order. Each message carries its target gateway node in the RocketMQ tag, and
// every gateway node subscribes only to its own tag.
const TopicGatewayPush = "aim-gateway-push"

// TopicOfflinePush carries notifications for recipients that have no live
// WebSocket connection. It is a NORMAL topic and skips the WebSocket chain.
const TopicOfflinePush = "aim-offline-push"

// SenderInfo is the sender snapshot carried with a push so gateways never have
// to look the sender up per recipient.
type SenderInfo struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// GatewayPushBatch is the unit core publishes to TopicGatewayPush. Every event
// in the batch is addressed to GatewayNodeID, and the message tag is that same
// node id. A gateway node consumes only batches tagged with its own node id.
type GatewayPushBatch struct {
	GatewayNodeID string      `json:"gateway_node_id"`
	Events        []PushEvent `json:"events"`
}

// PushEvent is one chat message fan-out published by core.
//
// Exactly one of TargetUserID, MemberIDs and TimelineCursor is set:
//   - direct conversations write fan out: one event per recipient, so every
//     recipient gets its own copy (TargetUserID set);
//   - small group conversations read fan out: a single conversation event carries
//     the member snapshot and each gateway node fans it out to its local
//     connections (MemberIDs set);
//   - large group conversations push a cursor only: MemberIDs carries the
//     member snapshot, TimelineCursor names the conversation seq the server has
//     archived, and Content is empty. Recipients pull the body from the timeline.
type PushEvent struct {
	tracing.TraceContextFields

	MessageID        int64       `json:"message_id"`
	IsSystem         bool        `json:"is_system,omitempty"`
	ConversationID   int64       `json:"conversation_id"`
	ConversationType string      `json:"conversation_type"`
	MessageType      string      `json:"message_type"`
	Content          string      `json:"content"`
	SenderID         int64       `json:"sender_id"`
	SentAt           int64       `json:"sent_at"`
	ClientMsgID      string      `json:"client_msg_id"`
	Mentions         []string    `json:"mentions"`
	SenderInfo       *SenderInfo `json:"sender_info,omitempty"`
	SourceDeviceID   string      `json:"source_device_id"`
	// OriginTraceID is the trace that produced this message (the sender's WS
	// frame trace carried through logic/core consumers). Gateways pass it to
	// clients so pushes stay anchored to the originating chain even if the push
	// itself is republished in another trace.
	OriginTraceID string `json:"origin_trace_id,omitempty"`

	TargetUserID int64   `json:"target_user_id,omitempty"`
	MemberIDs    []int64 `json:"member_ids,omitempty"`

	// TimelineCursor is the per-conversation seq (messages.seq) archived for this
	// message. A non-zero value marks a cursor-only push for large groups.
	// It is not a read receipt: last_read_message_id is a message_id and a
	// per-user value, this one is a seq and per-conversation.
	TimelineCursor int64 `json:"timeline_cursor,omitempty"`
}

// OfflinePushEvent reports a message for one recipient that was offline when
// core routed pushes. It is published to TopicOfflinePush instead of the
// WebSocket gateway path.
type OfflinePushEvent struct {
	tracing.TraceContextFields

	MessageID        int64       `json:"message_id"`
	IsSystem         bool        `json:"is_system,omitempty"`
	ConversationID   int64       `json:"conversation_id"`
	ConversationType string      `json:"conversation_type"`
	MessageType      string      `json:"message_type"`
	Content          string      `json:"content"`
	SenderID         int64       `json:"sender_id"`
	SentAt           int64       `json:"sent_at"`
	ClientMsgID      string      `json:"client_msg_id"`
	Mentions         []string    `json:"mentions"`
	SenderInfo       *SenderInfo `json:"sender_info,omitempty"`
	SourceDeviceID   string      `json:"source_device_id"`
	OriginTraceID    string      `json:"origin_trace_id,omitempty"`
	TargetUserID     int64       `json:"target_user_id"`
	TimelineCursor   int64       `json:"timeline_cursor,omitempty"`
}
