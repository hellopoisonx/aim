// Package orm holds GORM model definitions for the aim_logic database.
// Structs mirror app/logic/rpc/model/migrations 1:1. Migration SQL remains
// the single source of truth for the schema; never run AutoMigrate.
package orm

import (
	"time"

	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"

	shareduser "github.com/hellopoisonx/aim/app/shared/user"

	"github.com/hellopoisonx/aim/app/shared/pgtypes"
)

// Conversation maps table conversations (001, 004).
type Conversation struct {
	ID               int64                   `gorm:"column:id;primaryKey" json:"id"`
	LastSeq          int64                   `gorm:"column:last_seq;not null;default:0" json:"last_seq"`
	ConversationType sharedconversation.Type `gorm:"column:conversation_type;size:16;not null;default:direct" json:"conversation_type"`
	IsActive         bool                    `gorm:"column:is_active;not null;default:true" json:"is_active"`
	Name             string                  `gorm:"column:name;size:128;not null;default:''" json:"name"`
	Avatar           string                  `gorm:"column:avatar;size:512;not null;default:''" json:"avatar"`
	CreatorID        int64                   `gorm:"column:creator_id;not null;default:0" json:"creator_id"`
	CreatedAt        time.Time               `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName pins the physical table name (GORM default would be "conversations", keep explicit).
func (Conversation) TableName() string { return "conversations" }

// ConversationMember maps table conversation_members (001, 004).
type ConversationMember struct {
	ConversationID int64                   `gorm:"column:conversation_id;primaryKey" json:"conversation_id"`
	UserID         int64                   `gorm:"column:user_id;primaryKey" json:"user_id"`
	IsMuted        bool                    `gorm:"column:is_muted;not null;default:false" json:"is_muted"`
	MutedUntil     *time.Time              `gorm:"column:muted_until" json:"muted_until"`
	JoinedAt       time.Time               `gorm:"column:joined_at;not null;default:now()" json:"joined_at"`
	Role           sharedconversation.Role `gorm:"column:role;size:16;not null;default:member" json:"role"`
}

func (ConversationMember) TableName() string { return "conversation_members" }

// Friendship maps table friendships (001).
type Friendship struct {
	UserID    int64     `gorm:"column:user_id;primaryKey" json:"user_id"`
	FriendID  int64     `gorm:"column:friend_id;primaryKey" json:"friend_id"`
	Status    string    `gorm:"column:status;size:16;not null;default:pending" json:"status"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (Friendship) TableName() string { return "friendships" }

// Message maps table messages (002). Content/Mentions are JSONB columns.
type Message struct {
	ID             int64        `gorm:"column:id;primaryKey" json:"id"`
	Seq            int64        `gorm:"column:seq;not null" json:"seq"`
	ConversationID int64        `gorm:"column:conversation_id;not null" json:"conversation_id"`
	SenderID       int64        `gorm:"column:sender_id;not null" json:"sender_id"`
	MessageType    string       `gorm:"column:message_type;size:32;not null" json:"message_type"`
	Content        pgtypes.JSON `gorm:"column:content;type:jsonb;not null;default:'{}'" json:"content"`
	ClientMsgID    *string      `gorm:"column:client_msg_id;size:256" json:"client_msg_id"`
	Mentions       pgtypes.JSON `gorm:"column:mentions;type:jsonb;default:'[]'" json:"mentions"`
	CreatedAt      time.Time    `gorm:"column:created_at;not null" json:"created_at"`
}

func (Message) TableName() string { return "messages" }

// UserInfo maps table user_info (003, 006).
type UserInfo struct {
	ID        int64             `gorm:"column:id;primaryKey" json:"id"`
	Email     string            `gorm:"column:email;size:255;not null;uniqueIndex" json:"email"`
	Status    shareduser.Status `gorm:"column:status;not null;default:1" json:"status"`
	Nickname  string            `gorm:"column:nickname;size:255;not null" json:"nickname"`
	Avatar    string            `gorm:"column:avatar;size:255;not null;default:'https://implement.me'" json:"avatar"`
	UserType  shareduser.Type   `gorm:"column:user_type;size:16;not null;default:human" json:"user_type"`
	CreatedAt time.Time         `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt time.Time         `gorm:"column:updated_at;not null" json:"updated_at"`
}

// TableName pins the physical table name (GORM default would be "user_infos").
func (UserInfo) TableName() string { return "user_info" }

// ConversationReadState maps table conversation_read_states (005).
type ConversationReadState struct {
	ConversationID    int64     `gorm:"column:conversation_id;primaryKey" json:"conversation_id"`
	UserID            int64     `gorm:"column:user_id;primaryKey" json:"user_id"`
	LastReadMessageID int64     `gorm:"column:last_read_message_id;not null;default:0" json:"last_read_message_id"`
	UpdatedAt         time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (ConversationReadState) TableName() string { return "conversation_read_states" }

// FriendTag maps table friend_tags (012).
type FriendTag struct {
	ID        int64     `gorm:"column:id;primaryKey" json:"id"`
	UserID    int64     `gorm:"column:user_id;not null;uniqueIndex:friend_tags_user_name_unique,priority:1" json:"user_id"`
	Name      string    `gorm:"column:name;size:64;not null;uniqueIndex:friend_tags_user_name_unique,priority:2" json:"name"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (FriendTag) TableName() string { return "friend_tags" }

// FriendTagAssignment maps table friend_tag_assignments (012).
type FriendTagAssignment struct {
	UserID    int64     `gorm:"column:user_id;primaryKey" json:"user_id"`
	FriendID  int64     `gorm:"column:friend_id;primaryKey" json:"friend_id"`
	TagID     int64     `gorm:"column:tag_id;primaryKey" json:"tag_id"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (FriendTagAssignment) TableName() string { return "friend_tag_assignments" }

// CasbinRule maps table casbin_rule (016).
type CasbinRule struct {
	ID    int64  `gorm:"column:id;primaryKey"`
	Ptype string `gorm:"column:ptype;size:100;not null"`
	V0    string `gorm:"column:v0;size:100;not null;default:''"`
	V1    string `gorm:"column:v1;size:100;not null;default:''"`
	V2    string `gorm:"column:v2;size:100;not null;default:''"`
	V3    string `gorm:"column:v3;size:100;not null;default:''"`
	V4    string `gorm:"column:v4;size:100;not null;default:''"`
	V5    string `gorm:"column:v5;size:100;not null;default:''"`
}

func (CasbinRule) TableName() string { return "casbin_rule" }

func (r CasbinRule) Values() []string {
	return []string{r.V0, r.V1, r.V2, r.V3, r.V4, r.V5}
}
