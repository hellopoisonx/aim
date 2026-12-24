package openapisdk

import (
	"encoding/json"
	"errors"

	"github.com/hellopoisonx/aim/app/shared/openapiwebhook"
)

type WebhookEvent = openapiwebhook.Envelope
type WebhookMessage = openapiwebhook.Message

func HashWebhookSecret(plaintextSecret string) string {
	return openapiwebhook.HashSecret(plaintextSecret)
}
func VerifySignature(plaintextSecret string, rawBody []byte, signatureHeader string) bool {
	return openapiwebhook.VerifySignature(plaintextSecret, rawBody, signatureHeader)
}
func VerifySignatureWithSecretHash(secretHash string, rawBody []byte, signatureHeader string) bool {
	return openapiwebhook.VerifySignatureWithSecretHash(secretHash, rawBody, signatureHeader)
}

func ParseWebhookEvent(rawBody []byte) (*WebhookEvent, error) {
	var event WebhookEvent
	if err := json.Unmarshal(rawBody, &event); err != nil {
		return nil, err
	}
	if event.EventID == "" {
		return nil, errors.New("webhook event_id is required")
	}
	if event.Type == "" {
		return nil, errors.New("webhook type is required")
	}
	return &event, nil
}
