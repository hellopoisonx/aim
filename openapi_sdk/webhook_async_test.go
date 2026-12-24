package openapisdk

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/shared/openapiwebhook"
)

type captureHandler struct {
	events []WebhookEvent
	done   chan struct{}
}

func (h *captureHandler) HandleMessage(_ context.Context, event WebhookEvent) error {
	h.events = append(h.events, event)
	select {
	case h.done <- struct{}{}:
	default:
	}
	return nil
}

func TestAsyncProcessorVerifiesAndProcesses(t *testing.T) {
	secret := "test-secret"
	body := []byte(`{"event_id":"message.created:1","type":"message.created","app_id":"7"}`)
	sig := openapiwebhook.SignaturePrefix + openapiwebhook.Sign(openapiwebhook.HashSecret(secret), body)
	handler := &captureHandler{done: make(chan struct{}, 1)}
	p, err := NewAsyncProcessor(secret, handler)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.Start(ctx)
	defer func() { _ = p.Shutdown(ctx) }()

	req := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(body))
	req.Header.Set("X-AIM-Signature", sig)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d", rec.Code)
	}
	select {
	case <-handler.done:
	case <-time.After(time.Second):
		t.Fatal("handler not called")
	}
	if len(handler.events) != 1 || handler.events[0].AppID != "7" {
		t.Fatalf("events=%+v", handler.events)
	}
}
