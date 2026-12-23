package cache

// ConversationRecipients is the cached member snapshot core resolves for a
// conversation. It lives in app/shared/cache under NameConversationRecipients
// and is invalidated by logic on membership changes.
type ConversationRecipients struct {
	MemberIDs        []int64 `json:"member_ids"`
	ConversationType string  `json:"conversation_type"`
}

// SenderInfo is the cached sender block core resolves for a user id.
type SenderInfo struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}
