package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/config"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/webhooksign"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	"github.com/zeromicro/go-zero/core/logc"
)

const deliveryEventMessageCreated = "message.created"

type DeliveryStore interface {
	ListWebhookTargets(ctx context.Context, conversationID int64, archivedAt time.Time) ([]dao.WebhookTarget, error)
	GetApp(ctx context.Context, appID int64) (orm.OpenAPIApp, error)
	GetAppByShadowUserID(ctx context.Context, shadowUserID int64) (orm.OpenAPIApp, error)
	RecordEventAndDeliveries(ctx context.Context, receipt orm.OpenAPIEventReceipt, seeds []dao.DeliverySeed) (int, error)
	ClaimDueDeliveries(ctx context.Context, now time.Time, lockDuration time.Duration, limit int) ([]orm.OpenAPIWebhookDelivery, error)
	FinishDelivery(ctx context.Context, id int64, status, lastError string, nextAttemptAt time.Time, deliveredAt *time.Time) error
	RequeueDelivery(ctx context.Context, id int64, now time.Time) error
}

type DeliveryService struct {
	store  DeliveryStore
	authz  *authz.Engine
	client *http.Client
	conf   config.WebhookConf
	now    func() time.Time
}

func NewDeliveryService(store DeliveryStore, engine *authz.Engine, conf config.WebhookConf) *DeliveryService {
	timeout := time.Duration(conf.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &DeliveryService{
		store: store, authz: engine, conf: conf,
		client: &http.Client{Timeout: timeout}, now: time.Now,
	}
}

func (d *DeliveryService) SetClock(now func() time.Time) {
	if now != nil {
		d.now = now
	}
}

func (d *DeliveryService) SetHTTPClient(client *http.Client) {
	if client != nil {
		d.client = client
	}
}

// HandleTransferEvent maps the shared TransferEvent to generic webhook
// deliveries. It is safe under broker redelivery because receipt insertion and
// delivery creation share one database transaction keyed by deterministic event_id.
func (d *DeliveryService) HandleTransferEvent(ctx context.Context, _ string, value string) error {
	var event events.TransferEvent
	if err := json.Unmarshal([]byte(value), &event); err != nil {
		logc.Alert(ctx, fmt.Sprintf("openapi event consumer: bad payload: %v", err))
		return nil
	}
	if event.MessageID <= 0 || event.ConversationID <= 0 {
		logc.Alert(ctx, "openapi event consumer: missing message_id or conversation_id")
		return nil
	}
	ctx = tracing.ExtractTraceContext(ctx, event.TraceContextFields)
	eventID := "message.created:" + strconv.FormatInt(event.MessageID, 10)
	now := d.now()
	eventAt := now
	if event.Timestamp > 0 {
		eventAt = time.UnixMilli(event.Timestamp)
	}

	targets, err := d.store.ListWebhookTargets(ctx, event.ConversationID, eventAt)
	if err != nil {
		return err
	}
	senderAppID := ""
	if senderApp, getErr := d.store.GetAppByShadowUserID(ctx, event.SenderID); getErr == nil {
		senderAppID = strconv.FormatInt(senderApp.AppID, 10)
	}

	seeds := make([]dao.DeliverySeed, 0, len(targets))
	for _, target := range targets {
		if target.ShadowUserID == event.SenderID {
			continue // never call back the sender application's own webhook
		}
		if !jsonContainsString(target.Events, deliveryEventMessageCreated) {
			continue
		}
		if !webhookConditionsMatch(target, event) {
			continue
		}
		app, err := d.store.GetApp(ctx, target.AppID)
		if err != nil || app.Status != orm.AppStatusActive {
			continue
		}
		if !d.eventDeliveryAllowed(ctx, app) {
			continue
		}
		envelope := webhooksign.Envelope{
			EventID: eventID, Type: deliveryEventMessageCreated, AppID: strconv.FormatInt(target.AppID, 10),
			CreatedAt: eventAt.UnixMilli(), ConversationID: strconv.FormatInt(event.ConversationID, 10),
			Message: webhooksign.Message{
				MessageID:   strconv.FormatInt(event.MessageID, 10),
				SenderAppID: senderAppID, MessageType: event.MessageType, Content: event.Content,
				ClientMsgID: event.ClientMsgID, Mentions: event.Mentions, Timestamp: event.Timestamp,
			},
		}
		if senderAppID == "" {
			envelope.Message.SenderID = strconv.FormatInt(event.SenderID, 10)
		}
		payload, err := json.Marshal(envelope)
		if err != nil {
			logc.Errorf(ctx, "openapi event consumer: marshal envelope: %v", err)
			continue
		}
		seeds = append(seeds, dao.DeliverySeed{
			AppID: target.AppID, EventID: eventID, EventType: deliveryEventMessageCreated,
			ConversationID: event.ConversationID, MessageID: event.MessageID,
			URL: target.URL, SecretHash: target.SecretHash, Payload: payload,
			MaxAttempts: d.maxAttempts(),
		})
	}
	receipt := orm.OpenAPIEventReceipt{
		EventID: eventID, ConversationID: event.ConversationID, MessageID: event.MessageID,
		EventTimestamp: event.Timestamp, ProcessedAt: now,
	}
	_, err = d.store.RecordEventAndDeliveries(ctx, receipt, seeds)
	return err
}

func (d *DeliveryService) eventDeliveryAllowed(ctx context.Context, app orm.OpenAPIApp) bool {
	if d.authz == nil {
		return false
	}
	allowed, err := d.authz.Authorize(ctx, app.AppID, app.PolicyVersion, authz.Request{
		Subject: "app:" + strconv.FormatInt(app.AppID, 10), AppID: app.AppID,
		OwnerUserID: app.OwnerUserID, Kind: app.Kind, Resource: authz.ResourceEvent,
		Action: authz.ActionEventMessageCreated, WebhookEnabled: true,
	})
	if err != nil {
		logc.Alert(ctx, fmt.Sprintf("openapi delivery policy check failed app=%d: %v", app.AppID, err))
		return false
	}
	return allowed
}

func (d *DeliveryService) maxAttempts() int32 {
	if d.conf.MaxAttempts > 0 {
		return d.conf.MaxAttempts
	}
	return 8
}

func (d *DeliveryService) lockDuration() time.Duration {
	secs := d.conf.LockSeconds
	if secs <= 0 {
		secs = 30
	}
	return time.Duration(secs) * time.Second
}

func (d *DeliveryService) batchSize() int {
	if d.conf.BatchSize > 0 {
		return d.conf.BatchSize
	}
	return 20
}

// DispatchOnce claims due deliveries and sends one HTTP attempt for each.
func (d *DeliveryService) DispatchOnce(ctx context.Context) (int, error) {
	if d.conf.Disabled {
		return 0, nil
	}
	now := d.now()
	rows, err := d.store.ClaimDueDeliveries(ctx, now, d.lockDuration(), d.batchSize())
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		d.deliverOne(ctx, row, now)
	}
	return len(rows), nil
}

func (d *DeliveryService) deliverOne(ctx context.Context, row orm.OpenAPIWebhookDelivery, now time.Time) {
	app, err := d.store.GetApp(ctx, row.AppID)
	if err != nil || app.Status != orm.AppStatusActive || !d.eventDeliveryAllowed(ctx, app) {
		_ = d.store.FinishDelivery(ctx, row.ID, orm.DeliveryDead, "application inactive or event delivery denied by policy", now, nil)
		return
	}
	signature := webhooksign.SignaturePrefix + webhooksign.Sign(row.SecretHash, row.Payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, row.URL, bytes.NewReader(row.Payload))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "AIM-OpenAPI-Webhook/2")
		req.Header.Set("X-AIM-Signature", signature)
		req.Header.Set("X-AIM-Event-ID", row.EventID)
	}
	var sendErr error
	if err != nil {
		sendErr = err
	} else {
		resp, err := d.client.Do(req)
		if err != nil {
			sendErr = err
		} else {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				sendErr = fmt.Errorf("http status %d", resp.StatusCode)
			}
		}
	}
	if sendErr == nil {
		_ = d.store.FinishDelivery(ctx, row.ID, orm.DeliveryDelivered, "", now, &now)
		return
	}
	lastErr := truncateError(sendErr.Error())
	if row.Attempts >= row.MaxAttempts {
		_ = d.store.FinishDelivery(ctx, row.ID, orm.DeliveryDead, lastErr, now, nil)
		logc.Alert(ctx, fmt.Sprintf("openapi webhook delivery dead app=%d event=%s attempts=%d: %s", row.AppID, row.EventID, row.Attempts, lastErr))
		return
	}
	next := now.Add(d.backoff(row.Attempts))
	_ = d.store.FinishDelivery(ctx, row.ID, orm.DeliveryRetrying, lastErr, next, nil)
}

func (d *DeliveryService) backoff(attempts int32) time.Duration {
	base := d.conf.BaseBackoffMs
	if base <= 0 {
		base = 1000
	}
	maxMs := d.conf.MaxBackoffMs
	if maxMs <= 0 {
		maxMs = 300000
	}
	shift := min(max(attempts-1, 0), 20)
	ms := int64(base) << shift
	if ms > int64(maxMs) || ms <= 0 {
		ms = int64(maxMs)
	}
	return time.Duration(ms) * time.Millisecond
}

func truncateError(s string) string {
	if len(s) > 512 {
		return s[:512]
	}
	return s
}

func webhookConditionsMatch(target dao.WebhookTarget, event events.TransferEvent) bool {
	if len(target.Conditions) == 0 {
		return true
	}
	var conditions types.WebhookConditions
	if err := json.Unmarshal(target.Conditions, &conditions); err != nil {
		return false
	}
	if len(conditions.ConversationIds) > 0 && !containsString(conditions.ConversationIds, strconv.FormatInt(event.ConversationID, 10)) {
		return false
	}
	if len(conditions.MessageTypes) > 0 && !containsString(conditions.MessageTypes, event.MessageType) {
		return false
	}
	if conditions.MentionMe && !containsString(event.Mentions, strconv.FormatInt(target.ShadowUserID, 10)) {
		return false
	}
	if len(conditions.Keywords) > 0 {
		content := strings.ToLower(event.Content)
		matched := false
		for _, keyword := range conditions.Keywords {
			if keyword != "" && strings.Contains(content, strings.ToLower(keyword)) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == want {
			return true
		}
	}
	return false
}

func jsonContainsString(raw []byte, want string) bool {
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return false
	}
	for _, v := range values {
		if strings.TrimSpace(v) == want {
			return true
		}
	}
	return false
}

var _ = errors.Is

// RequeueDelivery resets a dead or failed delivery for manual replay. The
// deterministic event_id/delivery row is preserved so receivers can dedupe.
func (d *DeliveryService) RequeueDelivery(ctx context.Context, id int64) error {
	if id <= 0 {
		return fmt.Errorf("invalid delivery id %d", id)
	}
	return d.store.RequeueDelivery(ctx, id, d.now())
}
