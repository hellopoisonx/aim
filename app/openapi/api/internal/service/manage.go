package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/credential"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/zeromicro/go-zero/core/logc"
)

const defaultAppAvatar = "https://implement.me"

func (s *Service) CreateApp(ctx context.Context, ownerID int64, req *types.CreateAppRequest) (*types.CreateAppResponse, error) {
	if ownerID <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "owner user id is required")
	}
	if s.bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = orm.KindService
	}
	if kind != orm.KindService && kind != orm.KindBot {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "kind must be 'service' or 'bot'")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "name is required")
	}
	nickname := strings.TrimSpace(req.Nickname)
	if nickname == "" {
		nickname = name
	}
	avatar := strings.TrimSpace(req.Avatar)
	if avatar == "" {
		avatar = defaultAppAvatar
	}
	appID, err := s.nextID()
	if err != nil {
		return nil, err
	}
	shadowID, err := s.nextID()
	if err != nil {
		return nil, err
	}
	now := s.now()
	app, err := s.store.CreateApp(ctx, orm.OpenAPIApp{
		AppID: appID, OwnerUserID: ownerID, Kind: kind, Name: name, Nickname: nickname,
		Avatar: avatar, Description: strings.TrimSpace(req.Description),
		Status: orm.AppStatusProvisioning, ShadowUserID: shadowID, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "create application failed")
	}

	_, rpcErr := s.bridge.EnsureShadowIdentity(ctx, &logicpb.EnsureShadowIdentityReq{
		ShadowUserId: shadowID, Email: fmt.Sprintf("openapi-%d@external.aim", appID),
		Nickname: nickname, Avatar: avatar,
	})
	if rpcErr != nil {
		logc.Alert(ctx, fmt.Sprintf("openapi create app=%d provisioning shadow failed: %v", appID, rpcErr))
		return nil, errorx.SanitizeGRPCError(ctx, "openapi ensure shadow identity", rpcErr)
	}
	if err := s.installDefaultPolicies(ctx, app); err != nil {
		logc.Alert(ctx, fmt.Sprintf("openapi create app=%d default policy install failed: %v", appID, err))
		return nil, err
	}
	app, err = s.store.SetAppStatus(ctx, appID, orm.AppStatusActive)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "activate application failed")
	}
	return &types.CreateAppResponse{App: s.appView(app)}, nil
}

func (s *Service) installDefaultPolicies(ctx context.Context, app orm.OpenAPIApp) error {
	rules := authz.DefaultPolicies(app.AppID, app.OwnerUserID, app.Kind)
	rows := make([]orm.OpenAPIPolicy, 0, len(rules))
	for _, rule := range rules {
		conditions, err := authz.ConditionsToJSON(rule.Conditions)
		if err != nil {
			return errorx.NewCodeError(errorx.CodeInternal, "encode default policy failed")
		}
		rows = append(rows, orm.OpenAPIPolicy{
			Subject: rule.Subject, Resource: rule.Resource, Action: rule.Action,
			Effect: rule.Effect, Priority: rule.Priority, Conditions: conditions,
		})
	}
	version, err := s.store.ReplacePolicies(ctx, app.AppID, app.OwnerUserID, rows)
	if err != nil {
		return errorx.NewCodeError(errorx.CodeInternal, "install default policies failed")
	}
	if s.versions != nil {
		_ = s.versions.Set(ctx, app.AppID, version)
	}
	s.authz.Invalidate(ctx, app.AppID)
	return nil
}

func (s *Service) ListApps(ctx context.Context, ownerID int64) (*types.ListAppsResponse, error) {
	if ownerID <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "owner user id is required")
	}
	rows, err := s.store.ListAppsByOwner(ctx, ownerID)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "list applications failed")
	}
	out := make([]types.OpenAPIApp, 0, len(rows))
	for _, row := range rows {
		out = append(out, s.appView(row))
	}
	return &types.ListAppsResponse{Apps: out}, nil
}

func (s *Service) GetApp(ctx context.Context, ownerID int64, rawID string) (*types.GetAppResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceApp, authz.ActionAppRead)
	if err != nil {
		return nil, err
	}
	return &types.GetAppResponse{App: s.appView(app)}, nil
}

func (s *Service) UpdateApp(ctx context.Context, ownerID int64, req *types.UpdateAppRequest) (*types.UpdateAppResponse, error) {
	appID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceApp, authz.ActionAppUpdate)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "name is required")
	}
	nickname := strings.TrimSpace(req.Nickname)
	if nickname == "" {
		nickname = app.Nickname
	}
	avatar := strings.TrimSpace(req.Avatar)
	if avatar == "" {
		avatar = app.Avatar
	}
	updated, err := s.store.UpdateApp(ctx, appID, map[string]any{
		"name": name, "nickname": nickname, "avatar": avatar, "description": strings.TrimSpace(req.Description),
	})
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "update application failed")
	}
	if s.bridge != nil {
		if _, rpcErr := s.bridge.SyncShadowProfile(ctx, &logicpb.SyncShadowProfileReq{
			ShadowUserId: updated.ShadowUserID, Nickname: nickname, Avatar: avatar,
		}); rpcErr != nil {
			logc.Alert(ctx, fmt.Sprintf("openapi app=%d profile sync deferred: %v", appID, rpcErr))
			return nil, errorx.SanitizeGRPCError(ctx, "openapi sync shadow profile", rpcErr)
		}
	}
	return &types.UpdateAppResponse{App: s.appView(updated)}, nil
}

func (s *Service) SetAppEnabled(ctx context.Context, ownerID int64, rawID string, enabled bool) (*types.AppActionResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceApp, authz.ActionAppUpdate)
	if err != nil {
		return nil, err
	}
	if enabled {
		if app.Status == orm.AppStatusActive {
			return &types.AppActionResponse{App: s.appView(app)}, nil
		}
		if app.Status != orm.AppStatusDisabled {
			return nil, errorx.NewCodeError(errorx.CodeOpenAPIStateConflict, "application cannot be enabled from status "+app.Status)
		}
		if s.bridge == nil {
			return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
		}
		if _, rpcErr := s.bridge.SetShadowStatus(ctx, &logicpb.SetShadowStatusReq{ShadowUserId: app.ShadowUserID, Status: 1}); rpcErr != nil {
			return nil, errorx.SanitizeGRPCError(ctx, "openapi enable application", rpcErr)
		}
		updated, err := s.store.SetAppStatus(ctx, appID, orm.AppStatusActive)
		if err != nil {
			return nil, errorx.NewCodeError(errorx.CodeInternal, "activate application failed")
		}
		return &types.AppActionResponse{App: s.appView(updated)}, nil
	}

	if app.Status == orm.AppStatusDisabled {
		return &types.AppActionResponse{App: s.appView(app)}, nil
	}
	if app.Status != orm.AppStatusActive {
		return nil, errorx.NewCodeError(errorx.CodeOpenAPIStateConflict, "application cannot be disabled from status "+app.Status)
	}
	updated, err := s.store.SetAppStatus(ctx, appID, orm.AppStatusDisabled)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "disable application failed")
	}
	_, _ = s.store.RevokeAllCredentials(ctx, appID)
	s.cleanupAppBestEffort(ctx, updated)
	return &types.AppActionResponse{App: s.appView(updated)}, nil
}

func (s *Service) DeleteApp(ctx context.Context, ownerID int64, rawID string) (*types.DeleteAppResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	if _, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceApp, authz.ActionAppDelete); err != nil {
		return nil, err
	}
	_, _ = s.store.RevokeAllCredentials(ctx, appID)
	app, err := s.store.SetAppStatus(ctx, appID, orm.AppStatusDeleting)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "delete application failed")
	}
	if err := s.cleanupApp(ctx, app, true); err == nil {
		_, _ = s.store.SoftDeleteApp(ctx, appID, orm.AppStatusDeleted)
	} else {
		logc.Alert(ctx, fmt.Sprintf("openapi app=%d delete cleanup deferred: %v", appID, err))
	}
	return &types.DeleteAppResponse{Deleted: true}, nil
}

func (s *Service) cleanupAppBestEffort(ctx context.Context, app orm.OpenAPIApp) {
	if err := s.cleanupApp(ctx, app, true); err != nil {
		logc.Alert(ctx, fmt.Sprintf("openapi app=%d cleanup deferred to reconciler: %v", app.AppID, err))
	}
}

func (s *Service) cleanupApp(ctx context.Context, app orm.OpenAPIApp, uninstall bool) error {
	if s.bridge == nil {
		return errors.New("openapi bridge is not configured")
	}
	if _, err := s.bridge.SetShadowStatus(ctx, &logicpb.SetShadowStatusReq{ShadowUserId: app.ShadowUserID, Status: 0}); err != nil {
		if codeErr := bizCodeOf(err); codeErr == nil || codeErr.Code != errorx.CodeNotFound {
			return err
		}
	}
	if !uninstall {
		return nil
	}
	installs, err := s.store.ListLiveInstallations(ctx, app.AppID)
	if err != nil {
		return err
	}
	for _, inst := range installs {
		if inst.Status == orm.InstallationRevoked {
			continue
		}
		if inst.Status == orm.InstallationActive || inst.Status == orm.InstallationPending {
			_, _ = s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationRevoking, "", nil)
		}
		_, err := s.bridge.UninstallShadowMember(ctx, &logicpb.UninstallShadowMemberReq{
			ConversationId: inst.ConversationID, ShadowUserId: app.ShadowUserID, OperatorId: inst.InstallerID,
		})
		if err != nil {
			_, _ = s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationRevoking, "cleanup pending", nil)
			return err
		}
		if _, err := s.store.MarkInstallationRevoked(ctx, inst.ID, orm.InstallationRevoked, ""); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) CreateCredential(ctx context.Context, ownerID int64, req *types.CreateCredentialRequest) (*types.CreateCredentialResponse, error) {
	appID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceCredential, authz.ActionCredentialManage)
	if err != nil {
		return nil, err
	}
	if app.Status != orm.AppStatusActive {
		return nil, errorx.NewCodeError(errorx.CodeOpenAPIStateConflict, "application is not active")
	}
	scopes, err := normalizeScopes(req.Scopes)
	if err != nil {
		return nil, err
	}
	expiresAt, err := validateExpiry(req.ExpiresAt, s.now())
	if err != nil {
		return nil, err
	}
	return s.issueCredential(ctx, app.AppID, strings.TrimSpace(req.Name), scopes, expiresAt)
}

func validateExpiry(ms int64, now time.Time) (*time.Time, error) {
	if ms <= 0 {
		return nil, nil
	}
	t := time.UnixMilli(ms)
	if !t.After(now) {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "expires_at must be in the future")
	}
	return &t, nil
}

func (s *Service) issueCredential(ctx context.Context, appID int64, name string, scopes []string, expiresAt *time.Time) (*types.CreateCredentialResponse, error) {
	plaintext, err := credential.Generate()
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "generate credential failed")
	}
	credentialID, err := s.nextID()
	if err != nil {
		return nil, err
	}
	now := s.now()
	row, err := s.store.CreateCredential(ctx, orm.OpenAPICredential{
		CredentialID: credentialID, AppID: appID, Name: name,
		CredentialHash: credential.Hash(plaintext), Scopes: scopesJSON(scopes),
		ExpiresAt: expiresAt, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "create credential failed")
	}
	return &types.CreateCredentialResponse{Credential: s.credentialView(row), PlaintextSecret: plaintext}, nil
}

func (s *Service) ListCredentials(ctx context.Context, ownerID int64, rawID string) (*types.ListCredentialsResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	if _, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceCredential, authz.ActionCredentialManage); err != nil {
		return nil, err
	}
	rows, err := s.store.ListCredentials(ctx, appID)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "list credentials failed")
	}
	out := make([]types.OpenAPICredential, 0, len(rows))
	for _, row := range rows {
		out = append(out, s.credentialView(row))
	}
	return &types.ListCredentialsResponse{Credentials: out}, nil
}

func (s *Service) RotateCredential(ctx context.Context, ownerID int64, req *types.CredentialActionRequest) (*types.RotateCredentialResponse, error) {
	appID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	credentialID, err := parseID(req.CredentialId, "credential_id")
	if err != nil {
		return nil, err
	}
	if _, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceCredential, authz.ActionCredentialManage); err != nil {
		return nil, err
	}
	old, err := s.store.GetCredential(ctx, appID, credentialID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return nil, errorx.NewCodeError(errorx.CodeNotFound, "credential not found")
		}
		return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}
	if old.RevokedAt != nil {
		return nil, errorx.NewCodeError(errorx.CodeOpenAPIStateConflict, "credential is already revoked")
	}
	var scopes []string
	_ = json.Unmarshal(old.Scopes, &scopes)
	plaintext, err := credential.Generate()
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "generate credential failed")
	}
	newID, err := s.nextID()
	if err != nil {
		return nil, err
	}
	now := s.now()
	replacement, err := s.store.RotateCredential(ctx, credentialID, orm.OpenAPICredential{
		CredentialID: newID, AppID: appID, Name: old.Name,
		CredentialHash: credential.Hash(plaintext), Scopes: scopesJSON(scopes),
		ExpiresAt: old.ExpiresAt, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		if errors.Is(err, dao.ErrConflict) {
			return nil, errorx.NewCodeError(errorx.CodeOpenAPIStateConflict, "credential was revoked concurrently")
		}
		return nil, errorx.NewCodeError(errorx.CodeInternal, "rotate credential failed")
	}
	return &types.RotateCredentialResponse{Credential: s.credentialView(replacement), PlaintextSecret: plaintext}, nil
}

func (s *Service) RevokeCredential(ctx context.Context, ownerID int64, req *types.CredentialActionRequest) (*types.RevokeCredentialResponse, error) {
	appID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	credentialID, err := parseID(req.CredentialId, "credential_id")
	if err != nil {
		return nil, err
	}
	if _, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceCredential, authz.ActionCredentialManage); err != nil {
		return nil, err
	}
	rows, err := s.store.RevokeCredential(ctx, appID, credentialID)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "revoke credential failed")
	}
	if rows == 0 {
		if _, getErr := s.store.GetCredential(ctx, appID, credentialID); getErr != nil {
			if errors.Is(getErr, dao.ErrNotFound) {
				return nil, errorx.NewCodeError(errorx.CodeNotFound, "credential not found")
			}
			return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
		}
		return &types.RevokeCredentialResponse{Revoked: true}, nil
	}
	return &types.RevokeCredentialResponse{Revoked: true}, nil
}

func (s *Service) InstallApp(ctx context.Context, ownerID int64, req *types.InstallAppRequest) (*types.InstallAppResponse, error) {
	appID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	convID, err := parseID(req.ConversationId, "conversation_id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceInstallation, authz.ActionInstallationManage)
	if err != nil {
		return nil, err
	}
	if app.Status != orm.AppStatusActive {
		return nil, errorx.NewCodeError(errorx.CodeOpenAPIStateConflict, "application is not active")
	}
	if s.bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	existing, liveErr := s.store.GetLiveInstallation(ctx, appID, convID)
	switch {
	case liveErr == nil:
		if existing.Status == orm.InstallationActive {
			return &types.InstallAppResponse{Installation: s.installationView(existing)}, nil
		}
		if existing.Status == orm.InstallationRevoking {
			return nil, errorx.NewCodeError(errorx.CodeOpenAPIStateConflict, "installation is being revoked")
		}
	case !errors.Is(liveErr, dao.ErrNotFound):
		return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	default:
		now := s.now()
		existing, err = s.store.CreateInstallation(ctx, orm.OpenAPIInstallation{
			AppID: appID, ConversationID: convID, InstallerID: ownerID,
			Status: orm.InstallationPending, InstalledAt: now, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return nil, errorx.NewCodeError(errorx.CodeInternal, "create installation failed")
		}
	}
	if _, rpcErr := s.bridge.InstallShadowMember(ctx, &logicpb.InstallShadowMemberReq{
		ConversationId: convID, ShadowUserId: app.ShadowUserID, OperatorId: ownerID,
	}); rpcErr != nil {
		_, _ = s.store.UpdateInstallationStatus(ctx, existing.ID, orm.InstallationError, "bridge installation failed", nil)
		return nil, errorx.SanitizeGRPCError(ctx, "openapi install application", rpcErr)
	}
	active, err := s.store.ActivateInstallation(ctx, existing.ID, s.now())
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "activate installation failed")
	}
	return &types.InstallAppResponse{Installation: s.installationView(active)}, nil
}

func (s *Service) ListInstallations(ctx context.Context, ownerID int64, rawID string) (*types.ListInstallationsResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	if _, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceInstallation, authz.ActionInstallationManage); err != nil {
		return nil, err
	}
	rows, err := s.store.ListAllInstallations(ctx, appID)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "list installations failed")
	}
	out := make([]types.OpenAPIInstallation, 0, len(rows))
	for _, row := range rows {
		out = append(out, s.installationView(row))
	}
	return &types.ListInstallationsResponse{Installations: out}, nil
}

func (s *Service) UninstallApp(ctx context.Context, ownerID int64, req *types.UninstallAppRequest) (*types.UninstallAppResponse, error) {
	appID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	convID, err := parseID(req.ConversationId, "conversation_id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceInstallation, authz.ActionInstallationManage)
	if err != nil {
		return nil, err
	}
	inst, err := s.store.GetLiveInstallation(ctx, appID, convID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return &types.UninstallAppResponse{Uninstalled: false}, nil
		}
		return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}
	if inst.Status == orm.InstallationRevoking {
		return &types.UninstallAppResponse{Uninstalled: false}, nil
	}
	inst, err = s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationRevoking, "", nil)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "update installation failed")
	}
	if s.bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	if _, rpcErr := s.bridge.UninstallShadowMember(ctx, &logicpb.UninstallShadowMemberReq{
		ConversationId: convID, ShadowUserId: app.ShadowUserID, OperatorId: ownerID,
	}); rpcErr != nil {
		_, _ = s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationRevoking, "uninstall pending", nil)
		return nil, errorx.SanitizeGRPCError(ctx, "openapi uninstall application", rpcErr)
	}
	if _, err := s.store.MarkInstallationRevoked(ctx, inst.ID, orm.InstallationRevoked, ""); err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "finalize uninstall failed")
	}
	return &types.UninstallAppResponse{Uninstalled: true}, nil
}

func (s *Service) CreateDirectConversation(ctx context.Context, ownerID int64, rawID string) (*types.CreateDirectConversationResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourceInstallation, authz.ActionInstallationManage)
	if err != nil {
		return nil, err
	}
	if app.Status != orm.AppStatusActive {
		return nil, errorx.NewCodeError(errorx.CodeOpenAPIStateConflict, "application is not active")
	}
	if s.bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	resp, rpcErr := s.bridge.CreateExternalDirectConversation(ctx, &logicpb.CreateExternalDirectConversationReq{
		OperatorId: ownerID, ShadowUserId: app.ShadowUserID, Name: app.Nickname, Avatar: app.Avatar,
	})
	if rpcErr != nil {
		return nil, errorx.SanitizeGRPCError(ctx, "openapi create direct conversation", rpcErr)
	}
	conv := resp.GetConversation()
	if conv == nil || conv.GetId() <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "invalid conversation response")
	}
	now := s.now()
	if _, err := s.store.GetActiveInstallation(ctx, appID, conv.GetId()); err != nil {
		if !errors.Is(err, dao.ErrNotFound) {
			return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
		}
		_, createErr := s.store.CreateInstallation(ctx, orm.OpenAPIInstallation{
			AppID: appID, ConversationID: conv.GetId(), InstallerID: ownerID,
			Status: orm.InstallationActive, InstalledAt: now, CreatedAt: now, UpdatedAt: now,
		})
		if createErr != nil && !errors.Is(createErr, dao.ErrDuplicateKey) {
			return nil, errorx.NewCodeError(errorx.CodeInternal, "create installation failed")
		}
	}
	return &types.CreateDirectConversationResponse{Conversation: s.conversationView(conv)}, nil
}

func (s *Service) GetPolicies(ctx context.Context, ownerID int64, rawID string) (*types.GetPoliciesResponse, error) {
	appID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	if _, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourcePolicy, authz.ActionPolicyManage); err != nil {
		return nil, err
	}
	rows, err := s.store.ListPolicies(ctx, appID)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "list policies failed")
	}
	return &types.GetPoliciesResponse{AppId: rawID, Rules: policyViews(rows)}, nil
}

func (s *Service) SetPolicies(ctx context.Context, ownerID int64, req *types.SetPoliciesRequest) (*types.SetPoliciesResponse, error) {
	appID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	app, err := s.loadOwnedApp(ctx, ownerID, appID, authz.ResourcePolicy, authz.ActionPolicyManage)
	if err != nil {
		return nil, err
	}
	rows, err := policyRows(req.Rules)
	if err != nil {
		return nil, err
	}
	version, err := s.store.ReplacePolicies(ctx, appID, ownerID, rows)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "replace policies failed")
	}
	if s.versions != nil {
		_ = s.versions.Set(ctx, appID, version)
	}
	s.authz.Invalidate(ctx, appID)
	_ = app
	rows, err = s.store.ListPolicies(ctx, appID)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "list policies failed")
	}
	return &types.SetPoliciesResponse{AppId: req.Id, Rules: policyViews(rows)}, nil
}

func policyViews(rows []orm.OpenAPIPolicy) []types.PolicyRule {
	out := make([]types.PolicyRule, 0, len(rows))
	for _, row := range rows {
		var conditions []authz.Condition
		if len(row.Conditions) > 0 {
			_ = json.Unmarshal(row.Conditions, &conditions)
		}
		viewConds := make([]types.PolicyCondition, 0, len(conditions))
		for _, c := range conditions {
			viewConds = append(viewConds, types.PolicyCondition{Attribute: c.Attribute, Operator: c.Operator, Value: c.Value})
		}
		out = append(out, types.PolicyRule{
			Subject: row.Subject, Resource: row.Resource, Action: row.Action,
			Effect: row.Effect, Priority: row.Priority, Conditions: viewConds,
		})
	}
	return out
}

var allowedConditionAttrs = map[string]struct{}{
	"subject": {}, "app_id": {}, "owner_user_id": {}, "kind": {}, "credential_id": {},
	"resource": {}, "resource_owner_id": {}, "conversation_id": {}, "action": {},
	"installation_status": {}, "credential_status": {}, "webhook_enabled": {}, "scopes": {},
}

var allowedConditionOps = map[string]struct{}{
	authz.OperatorEq: {}, authz.OperatorNe: {}, authz.OperatorIn: {}, authz.OperatorNotIn: {},
	authz.OperatorPrefix: {}, authz.OperatorSuffix: {}, authz.OperatorContains: {},
	authz.OperatorNotContains: {}, authz.OperatorExists: {}, authz.OperatorNotExists: {},
}

func policyRows(rules []types.PolicyRule) ([]orm.OpenAPIPolicy, error) {
	if len(rules) == 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "rules must not be empty")
	}
	rows := make([]orm.OpenAPIPolicy, 0, len(rules))
	for _, rule := range rules {
		subject := strings.TrimSpace(rule.Subject)
		if subject == "" {
			subject = "*"
		}
		resource := strings.TrimSpace(rule.Resource)
		action := strings.TrimSpace(rule.Action)
		if resource == "" || action == "" {
			return nil, errorx.NewCodeError(errorx.CodeBadInput, "policy resource and action are required")
		}
		effect := strings.ToLower(strings.TrimSpace(rule.Effect))
		if effect != authz.EffectAllow && effect != authz.EffectDeny {
			return nil, errorx.NewCodeError(errorx.CodeBadInput, "policy effect must be allow or deny")
		}
		conditions := make([]authz.Condition, 0, len(rule.Conditions))
		for _, c := range rule.Conditions {
			attr := strings.TrimSpace(c.Attribute)
			op := strings.TrimSpace(c.Operator)
			if _, ok := allowedConditionAttrs[attr]; !ok {
				return nil, errorx.NewCodeErrorf(errorx.CodeBadInput, "unsupported policy condition attribute: %s", attr)
			}
			if _, ok := allowedConditionOps[op]; !ok {
				return nil, errorx.NewCodeErrorf(errorx.CodeBadInput, "unsupported policy condition operator: %s", op)
			}
			conditions = append(conditions, authz.Condition{Attribute: attr, Operator: op, Value: c.Value})
		}
		raw, err := authz.ConditionsToJSON(conditions)
		if err != nil {
			return nil, errorx.NewCodeError(errorx.CodeInternal, "encode policy conditions failed")
		}
		rows = append(rows, orm.OpenAPIPolicy{
			Subject: subject, Resource: resource, Action: action, Effect: effect,
			Priority: rule.Priority, Conditions: raw,
		})
	}
	return rows, nil
}
