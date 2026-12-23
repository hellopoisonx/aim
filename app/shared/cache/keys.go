package cache

import (
	"fmt"
	"strings"
)

const (
	prefixConversation      = "conv"
	prefixUser              = "user"
	prefixFriendship        = "friend"
	prefixBot               = "bot"
	prefixPresence          = "presence"
	prefixWsReplay          = "ws"
	prefixFocus             = "aim:focus"
	prefixConversationFocus = "aim:conv_focus"
	prefixSearch            = "search"
	prefixSender            = "sender"
)

const (
	NameConversation           = "conv"
	NameConversationMembers    = "conv_members"
	NameUser                   = "user"
	NameFriendship             = "friendship"
	NameUserType               = "user_type"
	NameBotToken               = "bot_token"
	NamePresence               = "presence"
	NameWsReplay               = "ws_replay"
	NameSearchResults          = "search_results"
	NameConversationRecipients = "conv_recipients"
	NameSenderInfo             = "sender_info"
)

// ConversationKey is the Redis/L1 key of a conversation row.
func ConversationKey(conversationID int64) string {
	return fmt.Sprintf("%s:%d", prefixConversation, conversationID)
}

// ConversationMembersKey is the Redis/L1 key of a conversation's member list.
func ConversationMembersKey(conversationID int64) string {
	return fmt.Sprintf("%s:members:%d", prefixConversation, conversationID)
}

// ConversationRecipientsKey is the Redis/L1 key of core's cached
// conversation recipients (member ids and conversation type).
func ConversationRecipientsKey(conversationID int64) string {
	return fmt.Sprintf("%s:recipients:%d", prefixConversation, conversationID)
}

// SenderInfoKey is the Redis/L1 key of core's cached sender block.
func SenderInfoKey(userID int64) string {
	return fmt.Sprintf("%s:%d", prefixSender, userID)
}

// UserKey is the Redis/L1 key of a user profile.
func UserKey(userID int64) string {
	return fmt.Sprintf("%s:%d", prefixUser, userID)
}

// UserTypeKey is the Redis/L1 key of a user's type (human/bot/system).
func UserTypeKey(userID int64) string {
	return fmt.Sprintf("%s:type:%d", prefixUser, userID)
}

// UserEmailKey is the Redis/L1 key of the email → user lookup.
func UserEmailKey(email string) string {
	return fmt.Sprintf("%s:email:%s", prefixUser, strings.ToLower(strings.TrimSpace(email)))
}

// FriendshipKey is the order-independent key of a friendship pair.
func FriendshipKey(userID1, userID2 int64) string {
	if userID1 > userID2 {
		userID1, userID2 = userID2, userID1
	}

	return fmt.Sprintf("%s:%d:%d", prefixFriendship, userID1, userID2)
}

// BotTokenKey is the Redis/L1 key of a bot token lookup by hash.
func BotTokenKey(tokenHash string) string {
	return fmt.Sprintf("%s:token:%s", prefixBot, tokenHash)
}

// PresenceKey is the Redis/L1 key of a user's presence set.
func PresenceKey(userID int64) string {
	return fmt.Sprintf("%s:%d", prefixPresence, userID)
}

// WsReplayKey locates the gateway WebSocket replay queue of one device.
func WsReplayKey(userID int64, deviceID string) string {
	return fmt.Sprintf("%s:replay:%d:%s", prefixWsReplay, userID, deviceID)
}

// FocusKey is the per-device focused-conversation key. The value is the
// conversation id the device is currently viewing, with a TTL.
func FocusKey(userID int64, deviceID string) string {
	return fmt.Sprintf("%s:%d:%s", prefixFocus, userID, deviceID)
}

// ConversationFocusKey is the per-conversation sorted set of focused devices.
// Members are [FocusMemberKey] and scores are the unix-millisecond expiry.
func ConversationFocusKey(conversationID int64) string {
	return fmt.Sprintf("%s:%d", prefixConversationFocus, conversationID)
}

// FocusMemberKey identifies one focused device inside a conversation's focus set.
func FocusMemberKey(userID int64, deviceID string) string {
	return fmt.Sprintf("%d:%s", userID, deviceID)
}

// SearchResultsKey is the Redis/L1 key of one cached search result page. The
// fingerprint must already be hashed so raw query text never enters a key.
func SearchResultsKey(userID int64, fingerprint string) string {
	return fmt.Sprintf("%s:results:%d:%s", prefixSearch, userID, fingerprint)
}
