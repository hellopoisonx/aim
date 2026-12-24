// Package openapisdk is the Go client and webhook helper library for the AIM
// OpenAPI v2 integration platform. Applications can be generic services or
// bots; both use the same app, credential, installation, policy and event model.
package openapisdk

const (
	KindService = "service"
	KindBot     = "bot"

	EventMessageCreated = "message.created"

	ScopeConversationList    = "conversation.list"
	ScopeConversationHistory = "conversation.history"
	ScopeConversationMembers = "conversation.members"
	ScopeMessageSend         = "message.send"
	ScopeReceiptRead         = "receipt.read"
	ScopeReceiptWrite        = "receipt.write"
	ScopeAttachmentDownload  = "attachment.download"
	ScopeWebhookManage       = "webhook.manage"
	ScopeWebhookSubscribe    = "webhook.subscribe"
)

type App struct {
	AppID        string `json:"app_id"`
	ShadowUserID string `json:"shadow_user_id"`
	OwnerUserID  string `json:"owner_user_id"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	Nickname     string `json:"nickname"`
	Avatar       string `json:"avatar"`
	Description  string `json:"description"`
	Status       string `json:"status"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type CreateAppRequest struct {
	Kind        string `json:"kind,omitempty"`
	Name        string `json:"name"`
	Nickname    string `json:"nickname,omitempty"`
	Avatar      string `json:"avatar,omitempty"`
	Description string `json:"description,omitempty"`
}
type CreateAppResponse struct {
	App App `json:"app"`
}
type ListAppsResponse struct {
	Apps []App `json:"apps"`
}
type GetAppResponse struct {
	App App `json:"app"`
}
type UpdateAppRequest struct {
	Name        string `json:"name"`
	Nickname    string `json:"nickname,omitempty"`
	Avatar      string `json:"avatar,omitempty"`
	Description string `json:"description,omitempty"`
}
type UpdateAppResponse struct {
	App App `json:"app"`
}
type AppActionResponse struct {
	App App `json:"app"`
}
type DeleteAppResponse struct {
	Deleted bool `json:"deleted"`
}

type Credential struct {
	CredentialID string   `json:"credential_id"`
	AppID        string   `json:"app_id"`
	Name         string   `json:"name"`
	Scopes       []string `json:"scopes"`
	Status       string   `json:"status"`
	ExpiresAt    int64    `json:"expires_at,omitempty"`
	RevokedAt    int64    `json:"revoked_at,omitempty"`
	CreatedAt    int64    `json:"created_at"`
}
type CreateCredentialRequest struct {
	Name      string   `json:"name,omitempty"`
	Scopes    []string `json:"scopes,omitempty"`
	ExpiresAt int64    `json:"expires_at,omitempty"`
}
type CreateCredentialResponse struct {
	Credential      Credential `json:"credential"`
	PlaintextSecret string     `json:"plaintext_secret"`
}
type ListCredentialsResponse struct {
	Credentials []Credential `json:"credentials"`
}
type RotateCredentialResponse struct {
	Credential      Credential `json:"credential"`
	PlaintextSecret string     `json:"plaintext_secret"`
}
type RevokeCredentialResponse struct {
	Revoked bool `json:"revoked"`
}

type Installation struct {
	AppID          string `json:"app_id"`
	ConversationID string `json:"conversation_id"`
	InstallerID    string `json:"installer_id"`
	Status         string `json:"status"`
	InstalledAt    int64  `json:"installed_at"`
	RevokedAt      int64  `json:"revoked_at,omitempty"`
	LastError      string `json:"last_error,omitempty"`
}
type InstallAppResponse struct {
	Installation Installation `json:"installation"`
}
type ListInstallationsResponse struct {
	Installations []Installation `json:"installations"`
}
type UninstallAppResponse struct {
	Uninstalled bool `json:"uninstalled"`
}
type CreateDirectConversationResponse struct {
	Conversation Conversation `json:"conversation"`
}

type PolicyCondition struct {
	Attribute string `json:"attribute"`
	Operator  string `json:"operator"`
	Value     string `json:"value"`
}
type PolicyRule struct {
	Subject    string            `json:"subject,omitempty"`
	Resource   string            `json:"resource"`
	Action     string            `json:"action"`
	Effect     string            `json:"effect"`
	Priority   int32             `json:"priority,omitempty"`
	Conditions []PolicyCondition `json:"conditions,omitempty"`
}
type GetPoliciesResponse struct {
	AppID string       `json:"app_id"`
	Rules []PolicyRule `json:"rules"`
}
type SetPoliciesResponse struct {
	AppID string       `json:"app_id"`
	Rules []PolicyRule `json:"rules"`
}

type Me struct {
	AppID        string   `json:"app_id"`
	ShadowUserID string   `json:"shadow_user_id"`
	Kind         string   `json:"kind"`
	Name         string   `json:"name"`
	Nickname     string   `json:"nickname"`
	Avatar       string   `json:"avatar"`
	Status       string   `json:"status"`
	Scopes       []string `json:"scopes"`
}
type GetMeResponse struct {
	App Me `json:"app"`
}

type Conversation struct {
	ConversationID   string `json:"conversation_id"`
	ConversationType string `json:"conversation_type"`
	Name             string `json:"name"`
	Avatar           string `json:"avatar"`
	CreatedAt        int64  `json:"created_at"`
}
type ListConversationsResponse struct {
	Conversations []Conversation `json:"conversations"`
}
type SendMessageRequest struct {
	ConversationID string   `json:"conversation_id"`
	MessageType    string   `json:"message_type"`
	Content        string   `json:"content"`
	ClientMsgID    string   `json:"client_msg_id"`
	Mentions       []string `json:"mentions,omitempty"`
}
type SendMessageResponse struct {
	MessageID   string `json:"message_id"`
	ClientMsgID string `json:"client_msg_id"`
	AcceptedAt  int64  `json:"accepted_at"`
}
type SenderInfo struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}
type MessageReadDetail struct {
	UserID            string `json:"user_id"`
	IsRead            bool   `json:"is_read"`
	LastReadMessageID string `json:"last_read_message_id"`
	UpdatedAt         int64  `json:"updated_at"`
	Email             string `json:"email"`
	Avatar            string `json:"avatar"`
	Name              string `json:"name,omitempty"`
}
type Message struct {
	ID             string              `json:"id"`
	ConversationID string              `json:"conversation_id"`
	SenderID       string              `json:"sender_id"`
	SenderInfo     SenderInfo          `json:"sender_info"`
	MessageType    string              `json:"message_type"`
	Content        string              `json:"content"`
	ClientMsgID    string              `json:"client_msg_id"`
	CreatedAt      int64               `json:"created_at"`
	IsSystem       bool                `json:"is_system,omitempty"`
	Mentions       []string            `json:"mentions,omitempty"`
	ReadDetails    []MessageReadDetail `json:"read_details"`
}
type ReadState struct {
	UserID            string `json:"user_id"`
	LastReadMessageID string `json:"last_read_message_id"`
	UpdatedAt         int64  `json:"updated_at"`
	Email             string `json:"email,omitempty"`
	Avatar            string `json:"avatar,omitempty"`
	Name              string `json:"name,omitempty"`
}
type GetConversationHistoryRequest struct {
	CursorCreatedAt int64
	CursorID        string
	Limit           int32
}
type GetConversationHistoryResponse struct {
	Messages            []Message   `json:"messages"`
	NextCursorCreatedAt int64       `json:"next_cursor_created_at"`
	NextCursorID        string      `json:"next_cursor_id"`
	HasMore             bool        `json:"has_more"`
	ReadStates          []ReadState `json:"read_states"`
}
type GetConversationMessagesRequest struct {
	CursorID  string
	Direction string
	Limit     int32
}
type GetConversationMessagesResponse struct {
	Messages     []Message `json:"messages"`
	NextCursorID string    `json:"next_cursor_id"`
	HasMore      bool      `json:"has_more"`
}
type Member struct {
	UserID   string `json:"user_id"`
	Email    string `json:"email"`
	Avatar   string `json:"avatar"`
	Role     string `json:"role"`
	JoinedAt int64  `json:"joined_at"`
	Name     string `json:"name,omitempty"`
}
type GetConversationMembersResponse struct {
	Members []Member `json:"members"`
}
type MarkReadRequest struct {
	LastReadMessageID string `json:"last_read_message_id"`
}
type MarkReadResponse struct {
	ReadState ReadState `json:"read_state"`
}
type ListReadStatesResponse struct {
	ReadStates []ReadState `json:"read_states"`
}
type DownloadAttachmentResponse struct {
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	ExpiresAt int64             `json:"expires_at"`
}
type WebhookConditions struct {
	ConversationIDs []string `json:"conversation_ids,omitempty"`
	MessageTypes    []string `json:"message_types,omitempty"`
	Keywords        []string `json:"keywords,omitempty"`
	MentionMe       bool     `json:"mention_me,omitempty"`
}
type WebhookConfig struct {
	URL        string            `json:"url"`
	Events     []string          `json:"events"`
	Conditions WebhookConditions `json:"conditions"`
	Enabled    bool              `json:"enabled"`
	UpdatedAt  int64             `json:"updated_at"`
}
type GetWebhookResponse struct {
	Configured bool          `json:"configured"`
	Webhook    WebhookConfig `json:"webhook"`
}
type SetWebhookRequest struct {
	URL          string             `json:"url"`
	Events       []string           `json:"events,omitempty"`
	Conditions   *WebhookConditions `json:"conditions,omitempty"`
	Enabled      *bool              `json:"enabled,omitempty"`
	Secret       string             `json:"secret,omitempty"`
	RotateSecret bool               `json:"rotate_secret,omitempty"`
}
type SetWebhookResponse struct {
	Webhook         WebhookConfig `json:"webhook"`
	PlaintextSecret string        `json:"plaintext_secret,omitempty"`
}
type DeleteWebhookResponse struct {
	Deleted bool `json:"deleted"`
}
