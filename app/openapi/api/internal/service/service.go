// Package service implements the OpenAPI application platform use cases.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	attachmentpb "github.com/hellopoisonx/aim/app/attachment/rpc/pb"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/config"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/identity"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/zeromicro/go-zero/core/logc"
)

type IDGenerator interface {
	NextID() (int64, error)
}

type PolicyVersionWriter interface {
	Set(ctx context.Context, appID, version int64) error
}

type Store interface {
	CreateApp(ctx context.Context, app orm.OpenAPIApp) (orm.OpenAPIApp, error)
	GetApp(ctx context.Context, appID int64) (orm.OpenAPIApp, error)
	ListAppsByOwner(ctx context.Context, ownerUserID int64) ([]orm.OpenAPIApp, error)
	UpdateApp(ctx context.Context, appID int64, fields map[string]any) (orm.OpenAPIApp, error)
	SetAppStatus(ctx context.Context, appID int64, status string) (orm.OpenAPIApp, error)
	SoftDeleteApp(ctx context.Context, appID int64, status string) (int64, error)
	ListAppsByStatus(ctx context.Context, statuses []string) ([]orm.OpenAPIApp, error)
	CreateCredential(ctx context.Context, row orm.OpenAPICredential) (orm.OpenAPICredential, error)
	GetCredential(ctx context.Context, appID, credentialID int64) (orm.OpenAPICredential, error)
	GetCredentialByHash(ctx context.Context, hash string) (orm.OpenAPICredential, error)
	ListCredentials(ctx context.Context, appID int64) ([]orm.OpenAPICredential, error)
	RevokeCredential(ctx context.Context, appID, credentialID int64) (int64, error)
	RevokeAllCredentials(ctx context.Context, appID int64) (int64, error)
	RotateCredential(ctx context.Context, oldCredentialID int64, replacement orm.OpenAPICredential) (orm.OpenAPICredential, error)
	ListLiveInstallations(ctx context.Context, appID int64) ([]orm.OpenAPIInstallation, error)
	ListAllInstallations(ctx context.Context, appID int64) ([]orm.OpenAPIInstallation, error)
	GetLiveInstallation(ctx context.Context, appID, conversationID int64) (orm.OpenAPIInstallation, error)
	GetActiveInstallation(ctx context.Context, appID, conversationID int64) (orm.OpenAPIInstallation, error)
	CreateInstallation(ctx context.Context, row orm.OpenAPIInstallation) (orm.OpenAPIInstallation, error)
	UpdateInstallationStatus(ctx context.Context, id int64, status, lastError string, revokedAt *time.Time) (orm.OpenAPIInstallation, error)
	ActivateInstallation(ctx context.Context, id int64, installedAt time.Time) (orm.OpenAPIInstallation, error)
	MarkInstallationRevoked(ctx context.Context, id int64, status, lastError string) (orm.OpenAPIInstallation, error)
	ListInstallationsByStatus(ctx context.Context, statuses []string) ([]orm.OpenAPIInstallation, error)
	ListPolicies(ctx context.Context, appID int64) ([]orm.OpenAPIPolicy, error)
	ReplacePolicies(ctx context.Context, appID, updatedBy int64, rules []orm.OpenAPIPolicy) (int64, error)
	GetWebhook(ctx context.Context, appID int64) (orm.OpenAPIWebhook, error)
	UpsertWebhook(ctx context.Context, row orm.OpenAPIWebhook) (orm.OpenAPIWebhook, error)
	DeleteWebhook(ctx context.Context, appID int64) (int64, error)
}

type Service struct {
	store      Store
	idGen      IDGenerator
	bridge     logicpb.OpenAPIBridgeServiceClient
	attachment attachmentpb.AttachmentServiceClient
	authz      *authz.Engine
	versions   PolicyVersionWriter
	config     config.Config
	now        func() time.Time
}

func New(store Store, idGen IDGenerator, bridge logicpb.OpenAPIBridgeServiceClient, attachment attachmentpb.AttachmentServiceClient, engine *authz.Engine, versions PolicyVersionWriter, cfg config.Config) *Service {
	return &Service{
		store: store, idGen: idGen, bridge: bridge, attachment: attachment,
		authz: engine, versions: versions, config: cfg, now: time.Now,
	}
}

func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

func parseID(raw, field string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, errorx.NewCodeErrorf(errorx.CodeBadInput, "%s must be a positive decimal id", field)
	}
	return id, nil
}

func (s *Service) nextID() (int64, error) {
	if s.idGen == nil {
		return 0, errorx.NewCodeError(errorx.CodeInternal, "id generator is not configured")
	}
	id, err := s.idGen.NextID()
	if err != nil {
		return 0, errorx.NewCodeError(errorx.CodeInternal, "id generation failed")
	}
	return id, nil
}

func (s *Service) authorizeManage(ctx context.Context, ownerID int64, app orm.OpenAPIApp, resource, action string) error {
	if app.OwnerUserID != ownerID {
		return errorx.NewCodeError(errorx.CodeForbidden, "application not owned by caller")
	}
	if s.authz == nil {
		return errorx.NewCodeError(errorx.CodeInternal, "policy engine is not configured")
	}
	allowed, err := s.authz.Authorize(ctx, app.AppID, app.PolicyVersion, authz.Request{
		Subject: "user:" + strconv.FormatInt(ownerID, 10), AppID: app.AppID,
		OwnerUserID: app.OwnerUserID, Kind: app.Kind, Resource: resource, Action: action,
	})
	if err != nil {
		logc.Errorf(ctx, "openapi policy evaluation failed app=%d action=%s: %v", app.AppID, action, err)
		return errorx.NewCodeError(errorx.CodeInternal, "permission evaluation failed")
	}
	if !allowed {
		return errorx.NewCodeError(errorx.CodeForbidden, "permission denied by policy")
	}
	return nil
}

func (s *Service) loadOwnedApp(ctx context.Context, ownerID int64, appID int64, resource, action string) (orm.OpenAPIApp, error) {
	if ownerID <= 0 {
		return orm.OpenAPIApp{}, errorx.NewCodeError(errorx.CodeBadInput, "owner user id is required")
	}
	app, err := s.store.GetApp(ctx, appID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return orm.OpenAPIApp{}, errorx.NewCodeError(errorx.CodeNotFound, "application not found")
		}
		return orm.OpenAPIApp{}, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}
	if err := s.authorizeManage(ctx, ownerID, app, resource, action); err != nil {
		return orm.OpenAPIApp{}, err
	}
	return app, nil
}

func (s *Service) authorizeRuntime(ctx context.Context, resource, action string, convID int64) (orm.OpenAPIApp, identity.AppIdentity, orm.OpenAPIInstallation, error) {
	id, ok := identity.AppFromContext(ctx)
	if !ok {
		return orm.OpenAPIApp{}, identity.AppIdentity{}, orm.OpenAPIInstallation{}, errorx.NewCodeError(errorx.CodeOpenAPICredentialInvalid, "missing application identity")
	}
	app, err := s.store.GetApp(ctx, id.AppID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return orm.OpenAPIApp{}, id, orm.OpenAPIInstallation{}, errorx.NewCodeError(errorx.CodeOpenAPIAppDisabled, "application is not active")
		}
		return orm.OpenAPIApp{}, id, orm.OpenAPIInstallation{}, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}
	if app.Status != orm.AppStatusActive || app.ShadowUserID != id.ShadowUserID {
		return orm.OpenAPIApp{}, id, orm.OpenAPIInstallation{}, errorx.NewCodeError(errorx.CodeOpenAPIAppDisabled, "application is not active")
	}
	var inst orm.OpenAPIInstallation
	instStatus := ""
	if convID > 0 {
		inst, err = s.store.GetActiveInstallation(ctx, app.AppID, convID)
		if err != nil {
			if errors.Is(err, dao.ErrNotFound) {
				return orm.OpenAPIApp{}, id, orm.OpenAPIInstallation{}, errorx.NewCodeError(errorx.CodeForbidden, "application is not installed in this conversation")
			}
			return orm.OpenAPIApp{}, id, orm.OpenAPIInstallation{}, errorx.NewCodeError(errorx.CodeInternal, "internal error")
		}
		instStatus = inst.Status
	}
	if s.authz == nil {
		return orm.OpenAPIApp{}, id, inst, errorx.NewCodeError(errorx.CodeInternal, "policy engine is not configured")
	}
	allowed, err := s.authz.Authorize(ctx, app.AppID, app.PolicyVersion, authz.Request{
		Subject: "credential:" + strconv.FormatInt(id.CredentialID, 10),
		AppID:   app.AppID, OwnerUserID: app.OwnerUserID, Kind: app.Kind,
		CredentialID: id.CredentialID, Scopes: id.Scopes, Resource: resource, Action: action,
		ConversationID: convID, InstallationStatus: instStatus, CredentialStatus: "active",
	})
	if err != nil {
		logc.Errorf(ctx, "openapi runtime policy evaluation failed app=%d action=%s: %v", app.AppID, action, err)
		return orm.OpenAPIApp{}, id, inst, errorx.NewCodeError(errorx.CodeInternal, "permission evaluation failed")
	}
	if !allowed {
		return orm.OpenAPIApp{}, id, inst, errorx.NewCodeError(errorx.CodeOpenAPIScopeDenied, "credential lacks required permission: "+action)
	}
	return app, id, inst, nil
}

func (s *Service) authorizeAppEvent(ctx context.Context, app orm.OpenAPIApp, action string) error {
	if s.authz == nil {
		return errorx.NewCodeError(errorx.CodeInternal, "policy engine is not configured")
	}
	allowed, err := s.authz.Authorize(ctx, app.AppID, app.PolicyVersion, authz.Request{
		Subject: "app:" + strconv.FormatInt(app.AppID, 10), AppID: app.AppID,
		OwnerUserID: app.OwnerUserID, Kind: app.Kind, Resource: authz.ResourceEvent,
		Action: action, WebhookEnabled: true,
	})
	if err != nil {
		logc.Errorf(ctx, "openapi event policy evaluation failed app=%d action=%s: %v", app.AppID, action, err)
		return errorx.NewCodeError(errorx.CodeInternal, "permission evaluation failed")
	}
	if !allowed {
		return errorx.NewCodeError(errorx.CodeOpenAPIScopeDenied, "event subscription denied by policy")
	}
	return nil
}

func bizCodeOf(err error) *errorx.CodeError {
	if err == nil {
		return nil
	}
	if direct, ok := errors.AsType[*errorx.CodeError](err); ok {
		return direct
	}
	return errorx.FromGRPCError(err)
}

func (s *Service) bridgeError(ctx context.Context, operation string, err error) error {
	if err == nil {
		return nil
	}
	codeErr := bizCodeOf(err)
	if codeErr != nil && codeErr.Code == errorx.CodeConversationNotMember {
		return errorx.NewCodeError(errorx.CodeForbidden, "application is no longer a member of this conversation")
	}
	return errorx.SanitizeGRPCError(ctx, operation, err)
}

func (s *Service) markMembershipDrift(ctx context.Context, inst orm.OpenAPIInstallation, err error) {
	codeErr := bizCodeOf(err)
	if codeErr == nil || codeErr.Code != errorx.CodeConversationNotMember {
		return
	}
	_, markErr := s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationError, "shadow membership removed in main IM", nil)
	if markErr != nil {
		logc.Errorf(ctx, "openapi mark installation %d drift failed: %v", inst.ID, markErr)
		return
	}
	logc.Alert(ctx, fmt.Sprintf("openapi installation drift detected app=%d conversation=%d: shadow member removed in main IM", inst.AppID, inst.ConversationID))
}

func (s *Service) appView(app orm.OpenAPIApp) types.OpenAPIApp {
	return types.OpenAPIApp{
		AppId: strconv.FormatInt(app.AppID, 10), ShadowUserId: strconv.FormatInt(app.ShadowUserID, 10),
		OwnerUserId: strconv.FormatInt(app.OwnerUserID, 10), Kind: app.Kind, Name: app.Name,
		Nickname: app.Nickname, Avatar: app.Avatar, Description: app.Description, Status: app.Status,
		CreatedAt: app.CreatedAt.UnixMilli(), UpdatedAt: app.UpdatedAt.UnixMilli(),
	}
}

func (s *Service) credentialView(row orm.OpenAPICredential) types.OpenAPICredential {
	var scopes []string
	if len(row.Scopes) > 0 {
		_ = json.Unmarshal(row.Scopes, &scopes)
	}
	status := "active"
	if row.RevokedAt != nil {
		status = "revoked"
	}
	view := types.OpenAPICredential{
		CredentialId: strconv.FormatInt(row.CredentialID, 10), AppId: strconv.FormatInt(row.AppID, 10),
		Name: row.Name, Scopes: scopes, Status: status, CreatedAt: row.CreatedAt.UnixMilli(),
	}
	if row.ExpiresAt != nil {
		view.ExpiresAt = row.ExpiresAt.UnixMilli()
	}
	if row.RevokedAt != nil {
		view.RevokedAt = row.RevokedAt.UnixMilli()
	}
	return view
}

func (s *Service) installationView(row orm.OpenAPIInstallation) types.OpenAPIInstallation {
	view := types.OpenAPIInstallation{
		AppId: strconv.FormatInt(row.AppID, 10), ConversationId: strconv.FormatInt(row.ConversationID, 10),
		InstallerId: strconv.FormatInt(row.InstallerID, 10), Status: row.Status,
		InstalledAt: row.InstalledAt.UnixMilli(), LastError: row.LastError,
	}
	if row.RevokedAt != nil {
		view.RevokedAt = row.RevokedAt.UnixMilli()
	}
	return view
}

func (s *Service) conversationView(conv *logicpb.ConversationResponse) types.OpenAPIConversation {
	return types.OpenAPIConversation{
		ConversationId: strconv.FormatInt(conv.GetId(), 10), ConversationType: conv.GetConversationType(),
		Name: conv.GetName(), Avatar: conv.GetAvatar(), CreatedAt: conv.GetCreatedAt(),
	}
}

func (s *Service) messageView(m *logicpb.MessageItem) types.MessageItem {
	readDetails := make([]types.MessageReadDetail, 0, len(m.GetReadDetails()))
	for _, rd := range m.GetReadDetails() {
		readDetails = append(readDetails, types.MessageReadDetail{
			UserId: strconv.FormatInt(rd.GetUserId(), 10), IsRead: rd.GetIsRead(),
			LastReadMessageId: strconv.FormatInt(rd.GetLastReadMessageId(), 10),
			UpdatedAt:         rd.GetUpdatedAt(), Email: rd.GetEmail(), Avatar: rd.GetAvatar(), Name: rd.GetName(),
		})
	}
	return types.MessageItem{
		Id: strconv.FormatInt(m.GetId(), 10), ConversationId: strconv.FormatInt(m.GetConversationId(), 10),
		SenderId:    strconv.FormatInt(m.GetSenderId(), 10),
		SenderInfo:  types.SenderInfo{Name: m.GetSenderInfo().GetName(), Email: m.GetSenderInfo().GetEmail()},
		MessageType: m.GetMessageType(), Content: m.GetContent(), ClientMsgId: m.GetClientMsgId(),
		CreatedAt: m.GetCreatedAt(), IsSystem: m.GetIsSystem(), Mentions: m.GetMentions(),
		ReadDetails: readDetails,
	}
}

func (s *Service) readStateView(st *logicpb.ReadStateItem) types.ReadState {
	return types.ReadState{
		UserId:            strconv.FormatInt(st.GetUserId(), 10),
		LastReadMessageId: strconv.FormatInt(st.GetLastReadMessageId(), 10), UpdatedAt: st.GetUpdatedAt(),
		Email: st.GetEmail(), Avatar: st.GetAvatar(), Name: st.GetName(),
	}
}

func defaultRuntimeScopes() []string {
	return []string{
		authz.ActionConversationList, authz.ActionConversationHistory, authz.ActionConversationMembers,
		authz.ActionMessageSend, authz.ActionReceiptRead, authz.ActionReceiptWrite,
		authz.ActionAttachmentDownload, authz.ActionWebhookManage, authz.ActionWebhookSubscribe,
	}
}

func allowedRuntimeScope(scope string) bool {
	return slices.Contains(defaultRuntimeScopes(), scope)
}

func normalizeScopes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return defaultRuntimeScopes(), nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, scope := range raw {
		scope = strings.TrimSpace(scope)
		if !allowedRuntimeScope(scope) {
			return nil, errorx.NewCodeErrorf(errorx.CodeBadInput, "unsupported credential scope: %s", scope)
		}
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		out = append(out, scope)
	}
	return out, nil
}

func scopesJSON(scopes []string) []byte {
	raw, _ := json.Marshal(scopes)
	return raw
}
