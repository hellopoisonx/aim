package openapisdk

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hellopoisonx/aim/app/shared/openapiwebhook"
)

func TestRuntimeAndManagementAuthSchemesAndBasePath(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/openapi/v2/me" {
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","body":{"app":{"app_id":"1","kind":"service","scopes":["message.send"]}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","body":{"app":{"app_id":"9","kind":"bot","status":"active"}}}`))
	}))
	defer srv.Close()

	client, err := NewClient(srv.URL, "aim_oa_test")
	if err != nil {
		t.Fatal(err)
	}
	me, err := client.GetMe(context.Background())
	if err != nil || gotAuth != "OpenAPI aim_oa_test" || gotPath != "/api/openapi/v2/me" || me.App.Kind != "service" {
		t.Fatalf("runtime request: auth=%q path=%q me=%+v err=%v", gotAuth, gotPath, me, err)
	}
	mc, err := NewManagementClient(srv.URL, "jwt-token")
	if err != nil {
		t.Fatal(err)
	}
	app, err := mc.CreateApp(context.Background(), CreateAppRequest{Kind: KindBot, Name: "demo"})
	if err != nil || gotAuth != "Bearer jwt-token" || gotPath != "/api/openapi/v2/apps" || app.App.Kind != "bot" {
		t.Fatalf("management request: auth=%q path=%q app=%+v err=%v", gotAuth, gotPath, app, err)
	}
}

func TestAPIErrorEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":40121,"msg":"credential revoked"}`))
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, "aim_oa_x")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetMe(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 401 || apiErr.Code != 40121 {
		t.Fatalf("unexpected error: %#v", err)
	}
}

func TestWebhookParseAndVerify(t *testing.T) {
	body := []byte(`{"event_id":"message.created:1","type":"message.created","app_id":"7"}`)
	secret := "secret-value"
	sig := VerifySignature(secret, body, "sha256="+SignForTest(secret, body))
	if !sig {
		t.Fatal("signature should verify with shared helper")
	}
	ev, err := ParseWebhookEvent(body)
	if err != nil || ev.EventID != "message.created:1" || ev.AppID != "7" {
		t.Fatalf("parse: %+v err=%v", ev, err)
	}
	if _, err := ParseWebhookEvent([]byte(`{}`)); err == nil {
		t.Fatal("missing event id must fail")
	}
}

func SignForTest(secret string, body []byte) string {
	return openapiwebhook.Sign(openapiwebhook.HashSecret(secret), body)
}
