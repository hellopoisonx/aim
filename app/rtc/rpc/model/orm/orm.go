// Package orm holds GORM models for the aim_rtc database. Structs mirror
// app/rtc/rpc/model/migrations; migration SQL remains the source of truth for DDL.
package orm

import "time"

const (
	CallStatusStarting = "starting"
	CallStatusActive   = "active"
	CallStatusEnded    = "ended"
	CallStatusFailed   = "failed"

	ParticipantStatusJoining = "joining"
	ParticipantStatusJoined  = "joined"
	ParticipantStatusLeft    = "left"

	EndReasonCreatorEnded     = "creator_ended"
	EndReasonLiveKitAPIDelete = "livekit_api_delete"
)

// RtcCall maps table rtc_calls. RoomName and the partial unique index on
// (conversation_id, status IN (starting, active)) guard one live call per
// conversation.
type RtcCall struct {
	ID              int64      `gorm:"column:id;primaryKey" json:"id"`
	ConversationID  int64      `gorm:"column:conversation_id;not null" json:"conversation_id"`
	RoomName        string     `gorm:"column:room_name;not null" json:"room_name"`
	CreatedBy       int64      `gorm:"column:created_by;not null" json:"created_by"`
	Status          string     `gorm:"column:status;not null" json:"status"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	StartedAt       *time.Time `gorm:"column:started_at" json:"started_at"`
	EndedAt         *time.Time `gorm:"column:ended_at" json:"ended_at"`
	EndedReason     string     `gorm:"column:ended_reason;not null;default:''" json:"ended_reason"`
	MaxParticipants int32      `gorm:"column:max_participants;not null;default:50" json:"max_participants"`
	LiveKitRoomSID  string     `gorm:"column:livekit_room_sid;not null;default:''" json:"livekit_room_sid"`
}

func (RtcCall) TableName() string { return "rtc_calls" }

// RtcParticipant maps table rtc_participants. Identity is a server-generated
// random UUID used as the LiveKit participant identity; DeviceID is stored for
// auditing and is never returned to other participants.
type RtcParticipant struct {
	ID          int64      `gorm:"column:id;primaryKey" json:"id"`
	CallID      int64      `gorm:"column:call_id;not null" json:"call_id"`
	UserID      int64      `gorm:"column:user_id;not null" json:"user_id"`
	DeviceID    string     `gorm:"column:device_id;not null" json:"device_id"`
	Identity    string     `gorm:"column:identity;not null" json:"identity"`
	Status      string     `gorm:"column:status;not null" json:"status"`
	JoinedAt    *time.Time `gorm:"column:joined_at" json:"joined_at"`
	LeftAt      *time.Time `gorm:"column:left_at" json:"left_at"`
	LastEventAt *time.Time `gorm:"column:last_event_at" json:"last_event_at"`
	CreatedAt   time.Time  `gorm:"column:created_at;not null" json:"created_at"`
}

func (RtcParticipant) TableName() string { return "rtc_participants" }

// RtcWebhookEvent maps table rtc_webhook_events. EventID is LiveKit's unique
// event identifier and is the idempotency key for webhook delivery.
type RtcWebhookEvent struct {
	EventID    string    `gorm:"column:event_id;primaryKey" json:"event_id"`
	CallID     int64     `gorm:"column:call_id;not null;default:0" json:"call_id"`
	EventType  string    `gorm:"column:event_type;not null" json:"event_type"`
	ReceivedAt time.Time `gorm:"column:received_at;not null" json:"received_at"`
}

func (RtcWebhookEvent) TableName() string { return "rtc_webhook_events" }
