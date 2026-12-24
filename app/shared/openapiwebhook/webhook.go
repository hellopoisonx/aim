// Package openapiwebhook is the shared OpenAPI webhook wire contract and
// HMAC-SHA256 signature format used by the server and openapi_sdk.
package openapiwebhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const SignaturePrefix = "sha256="

const EventMessageCreated = "message.created"

type Envelope struct {
	EventID          string  `json:"event_id"`
	Type             string  `json:"type"`
	AppID            string  `json:"app_id"`
	CreatedAt        int64   `json:"created_at"`
	ConversationID   string  `json:"conversation_id"`
	ConversationType string  `json:"conversation_type,omitempty"`
	Message          Message `json:"message"`
}

type Message struct {
	MessageID   string   `json:"message_id"`
	SenderAppID string   `json:"sender_app_id,omitempty"`
	SenderID    string   `json:"sender_id,omitempty"`
	MessageType string   `json:"message_type"`
	Content     string   `json:"content"`
	ClientMsgID string   `json:"client_msg_id,omitempty"`
	Mentions    []string `json:"mentions,omitempty"`
	Timestamp   int64    `json:"timestamp"`
}

func HashSecret(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// Sign returns the lowercase hex HMAC-SHA256 of rawBody keyed by secretHash.
func Sign(secretHash string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secretHash))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifySignatureWithSecretHash(secretHash string, body []byte, header string) bool {
	if secretHash == "" || !strings.HasPrefix(header, SignaturePrefix) {
		return false
	}
	got := strings.TrimPrefix(header, SignaturePrefix)
	return hmac.Equal([]byte(got), []byte(Sign(secretHash, body)))
}

func VerifySignature(plaintextSecret string, body []byte, header string) bool {
	if plaintextSecret == "" {
		return false
	}
	return VerifySignatureWithSecretHash(HashSecret(plaintextSecret), body, header)
}
