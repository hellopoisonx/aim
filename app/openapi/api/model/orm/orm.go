// Package orm holds GORM models for the aim_openapi database. Migration SQL is
// the schema source of truth; these structs mirror it column-for-column.
package orm

import (
	"time"

	"github.com/hellopoisonx/aim/app/shared/pgtypes"
)

const (
	KindService = "service"
	KindBot     = "bot"

	AppStatusProvisioning = "provisioning"
	AppStatusActive       = "active"
	AppStatusDisabled     = "disabled"
	AppStatusDeleting     = "deleting"
	AppStatusDeleted      = "deleted"

	InstallationPending  = "pending"
	InstallationActive   = "active"
	InstallationRevoking = "revoking"
	InstallationRevoked  = "revoked"
	InstallationError    = "error"

	DeliveryPending   = "pending"
	DeliveryRetrying  = "retrying"
	DeliveryDelivered = "delivered"
	DeliveryDead      = "dead"
)

type OpenAPIApp struct {
	AppID         int64      `gorm:"column:app_id;primaryKey" json:"app_id"`
	OwnerUserID   int64      `gorm:"column:owner_user_id;not null" json:"owner_user_id"`
	Kind          string     `gorm:"column:kind;not null;default:service" json:"kind"`
	Name          string     `gorm:"column:name;not null" json:"name"`
	Nickname      string     `gorm:"column:nickname;not null;default:''" json:"nickname"`
	Avatar        string     `gorm:"column:avatar;not null" json:"avatar"`
	Description   string     `gorm:"column:description;not null;default:''" json:"description"`
	Status        string     `gorm:"column:status;not null;default:provisioning" json:"status"`
	ShadowUserID  int64      `gorm:"column:shadow_user_id;not null;unique" json:"shadow_user_id"`
	PolicyVersion int64      `gorm:"column:policy_version;not null;default:0" json:"policy_version"`
	CreatedAt     time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
	DeletedAt     *time.Time `gorm:"column:deleted_at" json:"deleted_at"`
}

func (OpenAPIApp) TableName() string { return "openapi_apps" }

type OpenAPICredential struct {
	CredentialID   int64        `gorm:"column:credential_id;primaryKey" json:"credential_id"`
	AppID          int64        `gorm:"column:app_id;not null" json:"app_id"`
	Name           string       `gorm:"column:name;not null;default:''" json:"name"`
	CredentialHash string       `gorm:"column:credential_hash;not null;unique" json:"credential_hash"`
	Scopes         pgtypes.JSON `gorm:"column:scopes;type:jsonb;not null" json:"scopes"`
	ExpiresAt      *time.Time   `gorm:"column:expires_at" json:"expires_at"`
	RevokedAt      *time.Time   `gorm:"column:revoked_at" json:"revoked_at"`
	CreatedAt      time.Time    `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt      time.Time    `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (OpenAPICredential) TableName() string { return "openapi_credentials" }

type OpenAPIInstallation struct {
	ID             int64      `gorm:"column:id;primaryKey" json:"id"`
	AppID          int64      `gorm:"column:app_id;not null" json:"app_id"`
	ConversationID int64      `gorm:"column:conversation_id;not null" json:"conversation_id"`
	InstallerID    int64      `gorm:"column:installer_id;not null" json:"installer_id"`
	Status         string     `gorm:"column:status;not null;default:pending" json:"status"`
	InstalledAt    time.Time  `gorm:"column:installed_at;not null" json:"installed_at"`
	RevokedAt      *time.Time `gorm:"column:revoked_at" json:"revoked_at"`
	LastError      string     `gorm:"column:last_error;not null;default:''" json:"last_error"`
	CreatedAt      time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (OpenAPIInstallation) TableName() string { return "openapi_installations" }

type OpenAPIPolicy struct {
	ID         int64        `gorm:"column:id;primaryKey" json:"id"`
	AppID      int64        `gorm:"column:app_id;not null" json:"app_id"`
	Subject    string       `gorm:"column:subject;not null;default:*" json:"subject"`
	Resource   string       `gorm:"column:resource;not null" json:"resource"`
	Action     string       `gorm:"column:action;not null" json:"action"`
	Effect     string       `gorm:"column:effect;not null;default:allow" json:"effect"`
	Priority   int32        `gorm:"column:priority;not null;default:0" json:"priority"`
	Conditions pgtypes.JSON `gorm:"column:conditions;type:jsonb;not null" json:"conditions"`
	Enabled    bool         `gorm:"column:enabled;not null;default:true" json:"enabled"`
	Version    int64        `gorm:"column:version;not null;default:1" json:"version"`
	UpdatedBy  int64        `gorm:"column:updated_by;not null;default:0" json:"updated_by"`
	CreatedAt  time.Time    `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt  time.Time    `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (OpenAPIPolicy) TableName() string { return "openapi_policies" }

type OpenAPIWebhook struct {
	AppID      int64        `gorm:"column:app_id;primaryKey" json:"app_id"`
	URL        string       `gorm:"column:url;not null" json:"url"`
	SecretHash string       `gorm:"column:secret_hash;not null" json:"secret_hash"`
	Events     pgtypes.JSON `gorm:"column:events;type:jsonb;not null" json:"events"`
	Conditions pgtypes.JSON `gorm:"column:conditions;type:jsonb;not null" json:"conditions"`
	Enabled    bool         `gorm:"column:enabled;not null;default:true" json:"enabled"`
	CreatedAt  time.Time    `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt  time.Time    `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (OpenAPIWebhook) TableName() string { return "openapi_webhooks" }

type OpenAPIEventReceipt struct {
	EventID        string    `gorm:"column:event_id;primaryKey" json:"event_id"`
	ConversationID int64     `gorm:"column:conversation_id;not null" json:"conversation_id"`
	MessageID      int64     `gorm:"column:message_id;not null" json:"message_id"`
	EventTimestamp int64     `gorm:"column:event_timestamp;not null;default:0" json:"event_timestamp"`
	ProcessedAt    time.Time `gorm:"column:processed_at;not null" json:"processed_at"`
}

func (OpenAPIEventReceipt) TableName() string { return "openapi_event_receipts" }

type OpenAPIWebhookDelivery struct {
	ID             int64        `gorm:"column:id;primaryKey" json:"id"`
	AppID          int64        `gorm:"column:app_id;not null" json:"app_id"`
	EventID        string       `gorm:"column:event_id;not null" json:"event_id"`
	EventType      string       `gorm:"column:event_type;not null;default:message.created" json:"event_type"`
	ConversationID int64        `gorm:"column:conversation_id;not null" json:"conversation_id"`
	MessageID      int64        `gorm:"column:message_id;not null" json:"message_id"`
	URL            string       `gorm:"column:url;not null" json:"url"`
	SecretHash     string       `gorm:"column:secret_hash;not null" json:"secret_hash"`
	Payload        pgtypes.JSON `gorm:"column:payload;type:jsonb;not null" json:"payload"`
	Status         string       `gorm:"column:status;not null;default:pending" json:"status"`
	Attempts       int32        `gorm:"column:attempts;not null;default:0" json:"attempts"`
	MaxAttempts    int32        `gorm:"column:max_attempts;not null;default:8" json:"max_attempts"`
	NextAttemptAt  time.Time    `gorm:"column:next_attempt_at;not null" json:"next_attempt_at"`
	LockedUntil    *time.Time   `gorm:"column:locked_until" json:"locked_until"`
	LastError      string       `gorm:"column:last_error;not null;default:''" json:"last_error"`
	DeliveredAt    *time.Time   `gorm:"column:delivered_at" json:"delivered_at"`
	CreatedAt      time.Time    `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt      time.Time    `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (OpenAPIWebhookDelivery) TableName() string { return "openapi_webhook_deliveries" }
