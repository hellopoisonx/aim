// Package orm holds GORM model definitions for the aim_search database.
// Structs mirror app/search/rpc/model/migrations 1:1; migration SQL remains the
// single source of truth for the schema.
package orm

import (
	"time"

	"github.com/hellopoisonx/aim/app/shared/pgtypes"
)

// SearchDocument maps table search_documents. It stores references, permission
// metadata and the tsvector index only; there is deliberately no body column.
type SearchDocument struct {
	ID              int64              `gorm:"column:id;primaryKey" json:"id"`
	SourceType      string             `gorm:"column:source_type;not null" json:"source_type"`
	SourceID        string             `gorm:"column:source_id;not null" json:"source_id"`
	UserID          int64              `gorm:"column:user_id;not null;default:0" json:"user_id"`
	FriendID        int64              `gorm:"column:friend_id;not null;default:0" json:"friend_id"`
	ConversationID  int64              `gorm:"column:conversation_id;not null;default:0" json:"conversation_id"`
	MessageID       int64              `gorm:"column:message_id;not null;default:0" json:"message_id"`
	VisibleUserIDs  pgtypes.Int64Array `gorm:"column:visible_user_ids;type:bigint[];not null" json:"visible_user_ids"`
	IsPublic        bool               `gorm:"column:is_public;not null;default:false" json:"is_public"`
	SearchVector    *string            `gorm:"column:search_vector;type:tsvector" json:"search_vector,omitempty"`
	SourceCreatedAt time.Time          `gorm:"column:source_created_at;not null" json:"source_created_at"`
	SourceUpdatedAt time.Time          `gorm:"column:source_updated_at;not null" json:"source_updated_at"`
	IsDeleted       bool               `gorm:"column:is_deleted;not null;default:false" json:"is_deleted"`
	DeletedAt       *time.Time         `gorm:"column:deleted_at" json:"deleted_at"`
	LastEventID     int64              `gorm:"column:last_event_id;not null;default:0" json:"last_event_id"`
}

func (SearchDocument) TableName() string { return "search_documents" }
