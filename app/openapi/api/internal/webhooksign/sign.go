// Package webhooksign re-exports the shared OpenAPI webhook contract inside
// the openapi service.
package webhooksign

import "github.com/hellopoisonx/aim/app/shared/openapiwebhook"

type Envelope = openapiwebhook.Envelope
type Message = openapiwebhook.Message

const (
	SignaturePrefix     = openapiwebhook.SignaturePrefix
	EventMessageCreated = openapiwebhook.EventMessageCreated
)

func HashSecret(plaintext string) string         { return openapiwebhook.HashSecret(plaintext) }
func Sign(secretHash string, body []byte) string { return openapiwebhook.Sign(secretHash, body) }
func VerifySecretHash(secretHash string, body []byte, header string) bool {
	return openapiwebhook.VerifySignatureWithSecretHash(secretHash, body, header)
}
