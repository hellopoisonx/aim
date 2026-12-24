package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/credential"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/webhooksign"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

const webhookEventMessageCreated = "message.created"

func (s *Service) GetManagementWebhook(ctx context.Context, ownerID int64, rawID string) (*types.GetWebhookResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	if _, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceWebhook, authz.ActionWebhookManage); err != nil {
		return nil, err
	}
	return s.getWebhookView(ctx, appID)
}

func (s *Service) GetRuntimeWebhook(ctx context.Context) (*types.GetWebhookResponse, error) {
	app, _, _, err := s.authorizeRuntime(ctx, authz.ResourceWebhook, authz.ActionWebhookManage, 0)
	if err != nil {
		return nil, err
	}
	return s.getWebhookView(ctx, app.AppID)
}

func (s *Service) getWebhookView(ctx context.Context, appID int64) (*types.GetWebhookResponse, error) {
	row, err := s.store.GetWebhook(ctx, appID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return &types.GetWebhookResponse{Configured: false}, nil
		}
		return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}
	return &types.GetWebhookResponse{Configured: true, Webhook: webhookView(row)}, nil
}

func webhookView(row orm.OpenAPIWebhook) types.OpenAPIWebhookConfig {
	var events []string
	_ = json.Unmarshal(row.Events, &events)
	if events == nil {
		events = []string{}
	}
	return types.OpenAPIWebhookConfig{
		Url: row.URL, Events: events, Enabled: row.Enabled, UpdatedAt: row.UpdatedAt.UnixMilli(),
	}
}

func (s *Service) SetManagementWebhook(ctx context.Context, ownerID int64, req *types.SetAppWebhookRequest) (*types.SetWebhookResponse, error) {
	appID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceWebhook, authz.ActionWebhookManage)
	if err != nil {
		return nil, err
	}
	return s.setWebhook(ctx, app, req.Url, req.Events, req.Enabled, req.Secret, req.RotateSecret)
}

func (s *Service) SetRuntimeWebhook(ctx context.Context, req *types.SetWebhookRequest) (*types.SetWebhookResponse, error) {
	app, _, _, err := s.authorizeRuntime(ctx, authz.ResourceWebhook, authz.ActionWebhookManage, 0)
	if err != nil {
		return nil, err
	}
	return s.setWebhook(ctx, app, req.Url, req.Events, req.Enabled, req.Secret, req.RotateSecret)
}

func (s *Service) setWebhook(ctx context.Context, app orm.OpenAPIApp, rawURL string, rawEvents []string, enabledPtr *bool, secret string, rotate bool) (*types.SetWebhookResponse, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errorx.NewCodeError(errorx.CodeOpenAPIWebhookInvalid, "webhook url must be a valid http(s) URL")
	}
	if rotate && strings.TrimSpace(secret) != "" {
		return nil, errorx.NewCodeError(errorx.CodeOpenAPIWebhookInvalid, "secret and rotate_secret are mutually exclusive")
	}
	events := rawEvents
	if len(events) == 0 {
		events = []string{webhookEventMessageCreated}
	}
	seen := make(map[string]struct{}, len(events))
	normalized := make([]string, 0, len(events))
	for _, event := range events {
		event = strings.TrimSpace(event)
		if event != webhookEventMessageCreated {
			return nil, errorx.NewCodeErrorf(errorx.CodeOpenAPIWebhookInvalid, "unsupported webhook event: %s", event)
		}
		if _, ok := seen[event]; ok {
			continue
		}
		seen[event] = struct{}{}
		normalized = append(normalized, event)
	}
	if err := s.authorizeAppEvent(ctx, app, authz.ActionEventMessageCreated); err != nil {
		return nil, err
	}

	existing, existingErr := s.store.GetWebhook(ctx, app.AppID)
	hasExisting := existingErr == nil
	if existingErr != nil && !errors.Is(existingErr, dao.ErrNotFound) {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}
	enabled := true
	if hasExisting {
		enabled = existing.Enabled
	}
	if enabledPtr != nil {
		enabled = *enabledPtr
	}

	plaintext := ""
	secretHash := ""
	switch {
	case rotate:
		plaintext, err = credential.GenerateWebhookSecret()
		if err != nil {
			return nil, errorx.NewCodeError(errorx.CodeInternal, "generate webhook secret failed")
		}
		secretHash = webhooksign.HashSecret(plaintext)
	case strings.TrimSpace(secret) != "":
		secretHash = webhooksign.HashSecret(strings.TrimSpace(secret))
	case hasExisting:
		secretHash = existing.SecretHash
	default:
		plaintext, err = credential.GenerateWebhookSecret()
		if err != nil {
			return nil, errorx.NewCodeError(errorx.CodeInternal, "generate webhook secret failed")
		}
		secretHash = webhooksign.HashSecret(plaintext)
	}
	eventsJSON, err := json.Marshal(normalized)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "encode webhook events failed")
	}
	row, err := s.store.UpsertWebhook(ctx, orm.OpenAPIWebhook{
		AppID: app.AppID, URL: strings.TrimSpace(rawURL), SecretHash: secretHash,
		Events: eventsJSON, Enabled: enabled, UpdatedAt: s.now(),
	})
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "save webhook failed")
	}
	return &types.SetWebhookResponse{Webhook: webhookView(row), PlaintextSecret: plaintext}, nil
}

func (s *Service) DeleteManagementWebhook(ctx context.Context, ownerID int64, rawID string) (*types.DeleteWebhookResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	if _, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceWebhook, authz.ActionWebhookManage); err != nil {
		return nil, err
	}
	return s.deleteWebhook(ctx, appID)
}

func (s *Service) DeleteRuntimeWebhook(ctx context.Context) (*types.DeleteWebhookResponse, error) {
	app, _, _, err := s.authorizeRuntime(ctx, authz.ResourceWebhook, authz.ActionWebhookManage, 0)
	if err != nil {
		return nil, err
	}
	return s.deleteWebhook(ctx, app.AppID)
}

func (s *Service) deleteWebhook(ctx context.Context, appID int64) (*types.DeleteWebhookResponse, error) {
	rows, err := s.store.DeleteWebhook(ctx, appID)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "delete webhook failed")
	}
	return &types.DeleteWebhookResponse{Deleted: rows > 0}, nil
}
