package service

import (
	"bytes"
	"context"
	"errors"
	"net/http"

	"github.com/livekit/protocol/auth"
	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/webhook"
)

// MaxWebhookBodyBytes bounds the raw LiveKit webhook body accepted by the
// service. The gateway applies the same bound before reading the request.
const MaxWebhookBodyBytes = 1 << 20

// WebhookVerifier verifies the raw LiveKit webhook body and Authorization JWT
// using the configured API key/secret pair.
type WebhookVerifier interface {
	Receive(ctx context.Context, rawBody []byte, authorization string) (*livekit.WebhookEvent, error)
}

// LiveKitWebhookVerifier wraps the official LiveKit webhook receiver.
type LiveKitWebhookVerifier struct {
	provider auth.KeyProvider
}

func NewLiveKitWebhookVerifier(apiKey, apiSecret string) *LiveKitWebhookVerifier {
	return &LiveKitWebhookVerifier{provider: auth.NewSimpleKeyProvider(apiKey, apiSecret)}
}

var errWebhookBodyTooLarge = errors.New("livekit webhook body too large")

func (v *LiveKitWebhookVerifier) Receive(ctx context.Context, rawBody []byte, authorization string) (*livekit.WebhookEvent, error) {
	if len(rawBody) > MaxWebhookBodyBytes {
		return nil, errWebhookBodyTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://rtc.local/webhooks/livekit", bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Type", webhook.ContentType)
	return webhook.ReceiveWebhookEvent(req, v.provider)
}
