package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/config"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/webhooksign"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
	"github.com/stretchr/testify/require"
)

type fakeDeliveryStore struct {
	mu         sync.Mutex
	apps       map[int64]orm.OpenAPIApp
	shadowApps map[int64]orm.OpenAPIApp
	policies   map[int64][]orm.OpenAPIPolicy
	targets    []dao.WebhookTarget
	receipts   map[string]bool
	deliveries []orm.OpenAPIWebhookDelivery
	queued     []orm.OpenAPIWebhookDelivery
	finished   []orm.OpenAPIWebhookDelivery
}

func newFakeDeliveryStore() *fakeDeliveryStore {
	return &fakeDeliveryStore{
		apps: map[int64]orm.OpenAPIApp{}, shadowApps: map[int64]orm.OpenAPIApp{},
		policies: map[int64][]orm.OpenAPIPolicy{}, receipts: map[string]bool{},
	}
}
func (f *fakeDeliveryStore) ListWebhookTargets(_ context.Context, conversationID int64, cutoff time.Time) ([]dao.WebhookTarget, error) {
	var out []dao.WebhookTarget
	for _, t := range f.targets {
		if t.InstalledAt.After(cutoff) {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}
func (f *fakeDeliveryStore) GetApp(_ context.Context, id int64) (orm.OpenAPIApp, error) {
	a, ok := f.apps[id]
	if !ok {
		return orm.OpenAPIApp{}, dao.ErrNotFound
	}
	return a, nil
}
func (f *fakeDeliveryStore) GetAppByShadowUserID(_ context.Context, id int64) (orm.OpenAPIApp, error) {
	a, ok := f.shadowApps[id]
	if !ok {
		return orm.OpenAPIApp{}, dao.ErrNotFound
	}
	return a, nil
}
func (f *fakeDeliveryStore) RecordEventAndDeliveries(_ context.Context, receipt orm.OpenAPIEventReceipt, seeds []dao.DeliverySeed) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.receipts[receipt.EventID] {
		return 0, nil
	}
	f.receipts[receipt.EventID] = true
	for _, seed := range seeds {
		f.deliveries = append(f.deliveries, orm.OpenAPIWebhookDelivery{
			AppID: seed.AppID, EventID: seed.EventID, URL: seed.URL, SecretHash: seed.SecretHash,
			Payload: seed.Payload, MaxAttempts: seed.MaxAttempts, Status: orm.DeliveryPending,
		})
	}
	return 1, nil
}
func (f *fakeDeliveryStore) ClaimDueDeliveries(_ context.Context, _ time.Time, _ time.Duration, _ int) ([]orm.OpenAPIWebhookDelivery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]orm.OpenAPIWebhookDelivery, 0, len(f.queued))
	for _, row := range f.queued {
		row.Attempts++
		out = append(out, row)
	}
	f.queued = nil
	return out, nil
}
func (f *fakeDeliveryStore) FinishDelivery(_ context.Context, id int64, status, lastErr string, next time.Time, deliveredAt *time.Time) error {
	for i := range f.deliveries {
		if f.deliveries[i].ID == id {
			f.deliveries[i].Status = status
			f.deliveries[i].LastError = lastErr
			f.deliveries[i].NextAttemptAt = next
			f.deliveries[i].DeliveredAt = deliveredAt
			f.finished = append(f.finished, f.deliveries[i])
		}
	}
	return nil
}
func (f *fakeDeliveryStore) ListPolicies(_ context.Context, appID int64) ([]orm.OpenAPIPolicy, error) {
	return f.policies[appID], nil
}

func encodePolicy(rules []authz.Rule) []orm.OpenAPIPolicy {
	out := make([]orm.OpenAPIPolicy, 0, len(rules))
	for _, r := range rules {
		raw, _ := authz.ConditionsToJSON(r.Conditions)
		out = append(out, orm.OpenAPIPolicy{Subject: r.Subject, Resource: r.Resource, Action: r.Action, Effect: r.Effect, Conditions: raw, Enabled: true})
	}
	return out
}

func TestHandleTransferEventDeduplicatesAndFiltersTargets(t *testing.T) {
	st := newFakeDeliveryStore()
	now := time.UnixMilli(1_700_000_000_000)
	st.apps[1] = orm.OpenAPIApp{AppID: 1, OwnerUserID: 10, Kind: orm.KindService, Status: orm.AppStatusActive, ShadowUserID: 101}
	st.apps[2] = orm.OpenAPIApp{AppID: 2, OwnerUserID: 20, Kind: orm.KindBot, Status: orm.AppStatusActive, ShadowUserID: 102}
	st.shadowApps[101] = st.apps[1]
	// app 1 allowed by default; app 2 explicitly denied event delivery.
	st.policies[1] = encodePolicy(authz.DefaultPolicies(1, 10, orm.KindService))
	st.policies[2] = encodePolicy(append(authz.DefaultPolicies(2, 20, orm.KindBot), authz.Rule{Subject: "app:2", Resource: authz.ResourceEvent, Action: authz.ActionEventMessageCreated, Effect: authz.EffectDeny}))
	st.targets = []dao.WebhookTarget{
		{AppID: 1, ShadowUserID: 101, URL: "https://one.example/hook", SecretHash: "h1", Events: []byte(`["message.created"]`), InstalledAt: now.Add(-time.Hour)},
		{AppID: 2, ShadowUserID: 102, URL: "https://two.example/hook", SecretHash: "h2", Events: []byte(`["message.created"]`), InstalledAt: now.Add(-time.Hour)},
	}
	// remove self target duplicate effect by giving sender a human id in this case
	st.shadowApps = map[int64]orm.OpenAPIApp{} // sender 999 is a human
	engine := authz.NewEngine(st, nil)
	svc := NewDeliveryService(st, engine, config.WebhookConf{MaxAttempts: 3})
	svc.SetClock(func() time.Time { return now })
	ev := events.TransferEvent{MessageID: 55, ConversationID: 77, SenderID: 999, MessageType: "text", Content: "hi", ClientMsgID: "c1", Timestamp: now.UnixMilli()}
	body, _ := json.Marshal(ev)
	require.NoError(t, svc.HandleTransferEvent(context.Background(), "77", string(body)))
	require.Len(t, st.deliveries, 1, "denied app and self-callback must not create deliveries")
	require.Equal(t, int64(1), st.deliveries[0].AppID)
	require.Equal(t, "message.created:55", st.deliveries[0].EventID)
	var env webhooksign.Envelope
	require.NoError(t, json.Unmarshal(st.deliveries[0].Payload, &env))
	require.Equal(t, "1", env.AppID)
	require.Equal(t, "999", env.Message.SenderID)

	// Broker redelivery must not create new deliveries.
	require.NoError(t, svc.HandleTransferEvent(context.Background(), "77", string(body)))
	require.Len(t, st.deliveries, 1)
}

func TestHandleTransferEventRespectsInstallationTimeAndSubscription(t *testing.T) {
	st := newFakeDeliveryStore()
	now := time.UnixMilli(1_700_000_000_000)
	st.apps[1] = orm.OpenAPIApp{AppID: 1, OwnerUserID: 10, Kind: orm.KindService, Status: orm.AppStatusActive, ShadowUserID: 101}
	st.policies[1] = encodePolicy(authz.DefaultPolicies(1, 10, orm.KindService))
	st.targets = []dao.WebhookTarget{
		{AppID: 1, ShadowUserID: 101, URL: "https://one.example/hook", SecretHash: "h1", Events: []byte(`["message.created"]`), InstalledAt: now.Add(time.Second)},
		{AppID: 1, ShadowUserID: 101, URL: "https://one.example/hook", SecretHash: "h1", Events: []byte(`["other.event"]`), InstalledAt: now.Add(-time.Hour)},
	}
	svc := NewDeliveryService(st, authz.NewEngine(st, nil), config.WebhookConf{})
	svc.SetClock(func() time.Time { return now })
	ev := events.TransferEvent{MessageID: 56, ConversationID: 77, SenderID: 999, Content: "hi", Timestamp: now.UnixMilli()}
	body, _ := json.Marshal(ev)
	require.NoError(t, svc.HandleTransferEvent(context.Background(), "77", string(body)))
	require.Empty(t, st.deliveries)
}

type headerCapture struct {
	sig     string
	eventID string
	body    []byte
}

func TestDispatchOnceRetriesThenDeadAndSignsHeaders(t *testing.T) {
	st := newFakeDeliveryStore()
	now := time.UnixMilli(1_700_000_000_000)
	st.apps[7] = orm.OpenAPIApp{AppID: 7, OwnerUserID: 1, Kind: orm.KindService, Status: orm.AppStatusActive, ShadowUserID: 107}
	st.policies[7] = encodePolicy(authz.DefaultPolicies(7, 1, orm.KindService))
	var calls int
	var captured headerCapture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		captured = headerCapture{sig: r.Header.Get("X-AIM-Signature"), eventID: r.Header.Get("X-AIM-Event-ID"), body: body}
		if calls == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	payload := []byte(`{"event_id":"evt-1"}`)
	delivery := orm.OpenAPIWebhookDelivery{ID: 9, AppID: 7, EventID: "evt-1", URL: server.URL, SecretHash: webhooksign.HashSecret("secret"), Payload: payload, MaxAttempts: 2}
	st.deliveries = []orm.OpenAPIWebhookDelivery{delivery}
	st.queued = []orm.OpenAPIWebhookDelivery{delivery}

	conf := config.WebhookConf{BaseBackoffMs: 1000, MaxBackoffMs: 60000, MaxAttempts: 2}
	svc := NewDeliveryService(st, authz.NewEngine(st, nil), conf)
	svc.SetClock(func() time.Time { return now })
	n, err := svc.DispatchOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, 1, calls)
	require.Equal(t, orm.DeliveryRetrying, st.finished[0].Status)
	require.Equal(t, now.Add(time.Second), st.finished[0].NextAttemptAt)
	require.Equal(t, webhooksign.SignaturePrefix+webhooksign.Sign(webhooksign.HashSecret("secret"), payload), captured.sig)
	require.Equal(t, "evt-1", captured.eventID)

	// Second attempt exhausts max_attempts and becomes dead.
	second := delivery
	second.Status = orm.DeliveryRetrying
	second.Attempts = 1
	st.queued = []orm.OpenAPIWebhookDelivery{second}
	calls = 0 // server still fails because calls resets to 1 -> 500
	_, err = svc.DispatchOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, orm.DeliveryDead, st.finished[len(st.finished)-1].Status)
}

func TestDispatchDeniedByPolicyNeverPosts(t *testing.T) {
	st := newFakeDeliveryStore()
	now := time.UnixMilli(1_700_000_000_000)
	st.apps[8] = orm.OpenAPIApp{AppID: 8, OwnerUserID: 1, Kind: orm.KindBot, Status: orm.AppStatusActive}
	st.policies[8] = encodePolicy(append(authz.DefaultPolicies(8, 1, orm.KindBot), authz.Rule{Subject: "app:8", Resource: authz.ResourceEvent, Action: authz.ActionEventMessageCreated, Effect: authz.EffectDeny}))
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(200) }))
	defer server.Close()
	row := orm.OpenAPIWebhookDelivery{ID: 1, AppID: 8, EventID: "evt", URL: server.URL, SecretHash: "h", Payload: []byte(`{}`), MaxAttempts: 3}
	st.deliveries = []orm.OpenAPIWebhookDelivery{row}
	st.queued = []orm.OpenAPIWebhookDelivery{row}
	svc := NewDeliveryService(st, authz.NewEngine(st, nil), config.WebhookConf{})
	svc.SetClock(func() time.Time { return now })
	_, err := svc.DispatchOnce(context.Background())
	require.NoError(t, err)
	require.False(t, called)
	require.Equal(t, orm.DeliveryDead, st.finished[0].Status)
}

var _ = errors.New
var _ = strconv.Itoa
var _ = pgtypes.JSON(nil)

func (f *fakeDeliveryStore) RequeueDelivery(_ context.Context, id int64, now time.Time) error {
	for i := range f.deliveries {
		if f.deliveries[i].ID == id {
			f.deliveries[i].Status = orm.DeliveryPending
			f.deliveries[i].Attempts = 0
			f.deliveries[i].NextAttemptAt = now
			return nil
		}
	}
	return dao.ErrNotFound
}
