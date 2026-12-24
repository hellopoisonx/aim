package service

import (
	"context"
	"errors"
	"fmt"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/zeromicro/go-zero/core/logc"
)

// ReconcileOnce converges local lifecycle rows with the main IM using
// idempotent bridge calls. It retries provisioning/cleanup/pending/revoking
// operations but never restores a shadow member removed by a main IM admin;
// such active installations are marked error for operators to review.
func (s *Service) ReconcileOnce(ctx context.Context) error {
	apps, err := s.store.ListAppsByStatus(ctx, []string{
		orm.AppStatusProvisioning, orm.AppStatusActive, orm.AppStatusDisabled, orm.AppStatusDeleting,
	})
	if err != nil {
		return err
	}
	var firstErr error
	for _, app := range apps {
		if err := s.reconcileApp(ctx, app); err != nil {
			firstErr = errors.Join(firstErr, fmt.Errorf("app %d: %w", app.AppID, err))
		}
	}

	installs, err := s.store.ListInstallationsByStatus(ctx, []string{
		orm.InstallationPending, orm.InstallationRevoking, orm.InstallationActive,
	})
	if err != nil {
		return errors.Join(firstErr, err)
	}
	appsByID := make(map[int64]orm.OpenAPIApp, len(apps))
	for _, app := range apps {
		appsByID[app.AppID] = app
	}
	for _, inst := range installs {
		app, ok := appsByID[inst.AppID]
		if !ok {
			continue
		}
		if app.Status != orm.AppStatusActive {
			continue
		}
		if err := s.reconcileInstallation(ctx, app, inst); err != nil {
			firstErr = errors.Join(firstErr, fmt.Errorf("installation %d: %w", inst.ID, err))
		}
	}
	return firstErr
}

func (s *Service) reconcileApp(ctx context.Context, app orm.OpenAPIApp) error {
	if s.bridge == nil {
		return errors.New("openapi bridge is not configured")
	}
	switch app.Status {
	case orm.AppStatusProvisioning:
		if _, err := s.bridge.EnsureShadowIdentity(ctx, &logicpb.EnsureShadowIdentityReq{
			ShadowUserId: app.ShadowUserID, Email: fmt.Sprintf("openapi-%d@external.aim", app.AppID),
			Nickname: app.Nickname, Avatar: app.Avatar,
		}); err != nil {
			return err
		}
		if app.PolicyVersion == 0 {
			if err := s.installDefaultPolicies(ctx, app); err != nil {
				return err
			}
		}
		_, err := s.store.SetAppStatus(ctx, app.AppID, orm.AppStatusActive)
		return err
	case orm.AppStatusDisabled:
		return s.cleanupApp(ctx, app, true)
	case orm.AppStatusDeleting:
		if err := s.cleanupApp(ctx, app, true); err != nil {
			return err
		}
		_, err := s.store.SoftDeleteApp(ctx, app.AppID, orm.AppStatusDeleted)
		return err
	case orm.AppStatusActive:
		if _, err := s.bridge.SyncShadowProfile(ctx, &logicpb.SyncShadowProfileReq{
			ShadowUserId: app.ShadowUserID, Nickname: app.Nickname, Avatar: app.Avatar,
		}); err != nil {
			// The shadow may not be created yet if an earlier provisioning step
			// rolled back after activation; fall back to Ensure on NotFound.
			codeErr := bizCodeOf(err)
			if codeErr == nil || codeErr.Code != errorx.CodeNotFound {
				return err
			}
			if _, ensureErr := s.bridge.EnsureShadowIdentity(ctx, &logicpb.EnsureShadowIdentityReq{
				ShadowUserId: app.ShadowUserID, Email: fmt.Sprintf("openapi-%d@external.aim", app.AppID),
				Nickname: app.Nickname, Avatar: app.Avatar,
			}); ensureErr != nil {
				return ensureErr
			}
		}
	}
	return nil
}

func (s *Service) reconcileInstallation(ctx context.Context, app orm.OpenAPIApp, inst orm.OpenAPIInstallation) error {
	if s.bridge == nil {
		return errors.New("openapi bridge is not configured")
	}
	switch inst.Status {
	case orm.InstallationPending:
		if _, err := s.bridge.InstallShadowMember(ctx, &logicpb.InstallShadowMemberReq{
			ConversationId: inst.ConversationID, ShadowUserId: app.ShadowUserID, OperatorId: inst.InstallerID,
		}); err != nil {
			_, _ = s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationPending, "install retry pending", nil)
			return err
		}
		_, err := s.store.ActivateInstallation(ctx, inst.ID, s.now())
		return err
	case orm.InstallationRevoking:
		if _, err := s.bridge.UninstallShadowMember(ctx, &logicpb.UninstallShadowMemberReq{
			ConversationId: inst.ConversationID, ShadowUserId: app.ShadowUserID, OperatorId: inst.InstallerID,
		}); err != nil {
			_, _ = s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationRevoking, "uninstall retry pending", nil)
			return err
		}
		_, err := s.store.MarkInstallationRevoked(ctx, inst.ID, orm.InstallationRevoked, "")
		return err
	case orm.InstallationActive:
		// Verify the shadow is still a member. A missing member is drift: mark
		// error and alert, never silently re-add the app to the conversation.
		resp, err := s.bridge.GetExternalConversationMembers(ctx, &logicpb.GetExternalConversationMembersReq{
			ShadowUserId: app.ShadowUserID, ConversationId: inst.ConversationID,
		})
		if err != nil {
			codeErr := bizCodeOf(err)
			if codeErr != nil && codeErr.Code == errorx.CodeConversationNotMember {
				_, markErr := s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationError, "shadow membership removed in main IM", nil)
				logc.Alert(ctx, fmt.Sprintf("openapi reconcile drift app=%d conversation=%d", app.AppID, inst.ConversationID))
				return markErr
			}
			if codeErr != nil && (codeErr.Code == errorx.CodeConversationNotFound || codeErr.Code == errorx.CodeNotFound) {
				_, markErr := s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationError, "conversation not found", nil)
				return markErr
			}
			return err
		}
		found := false
		for _, member := range resp.GetMembers() {
			if member.GetUserId() == app.ShadowUserID {
				found = true
				break
			}
		}
		if !found {
			_, err := s.store.UpdateInstallationStatus(ctx, inst.ID, orm.InstallationError, "shadow membership missing", nil)
			logc.Alert(ctx, fmt.Sprintf("openapi reconcile drift app=%d conversation=%d shadow missing", app.AppID, inst.ConversationID))
			return err
		}
	}
	return nil
}

var _ = dao.ErrNotFound
