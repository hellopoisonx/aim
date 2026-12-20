// Package events defines the broker payloads exchanged between AIM services.
//
// One struct per topic keeps producers and consumers on the same contract:
// a service that publishes untyped maps or redeclares a private copy of the
// payload drifts silently the first time a field is added.
package events

import "github.com/hellopoisonx/aim/app/shared/tracing"

// TopicMessageTransfer carries a message from core to delivery, archiving and
// WebSocket fan-out consumers.
const TopicMessageTransfer = "aim-message-transfer"

// TopicConversationEvents carries the transactional events logic publishes with
// a conversation mutation; their TransferEvents are the group system messages
// core delivers.
const TopicConversationEvents = "aim-conversation-events"

// TransferEvent is published by core TransferLogic after a message is accepted.
type TransferEvent struct {
	tracing.TraceContextFields

	MessageID      int64    `json:"message_id"`
	SenderID       int64    `json:"sender_id"`
	DeviceID       string   `json:"device_id"`
	ConversationID int64    `json:"conversation_id"`
	MessageType    string   `json:"message_type"`
	Content        string   `json:"content"`
	ClientMsgID    string   `json:"client_msg_id"`
	Mentions       []string `json:"mentions"`
	Timestamp      int64    `json:"timestamp"`

	// IsSystem marks a group system message authored by the server. It rides
	// the same archive and delivery path as a user message; the archive step
	// allocates its timeline seq and warms the window before any push goes out.
	IsSystem bool `json:"is_system,omitempty"`
	// TargetUserIDs names the recipients of a system message when they differ
	// from the current members (a removed or departed member is still notified).
	TargetUserIDs []int64 `json:"target_user_ids,omitempty"`
}
