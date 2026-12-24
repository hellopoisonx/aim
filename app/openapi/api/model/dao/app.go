package dao

import (
	"context"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"gorm.io/gorm"
)

func (s *Store) CreateApp(ctx context.Context, app orm.OpenAPIApp) (orm.OpenAPIApp, error) {
	if err := s.db.WithContext(ctx).Create(&app).Error; err != nil {
		return orm.OpenAPIApp{}, err
	}
	return app, nil
}

func (s *Store) GetApp(ctx context.Context, appID int64) (orm.OpenAPIApp, error) {
	var app orm.OpenAPIApp
	if err := s.db.WithContext(ctx).Where("app_id = ? AND deleted_at IS NULL", appID).First(&app).Error; err != nil {
		return orm.OpenAPIApp{}, err
	}
	return app, nil
}

func (s *Store) GetAppByShadowUserID(ctx context.Context, shadowUserID int64) (orm.OpenAPIApp, error) {
	var app orm.OpenAPIApp
	if err := s.db.WithContext(ctx).Where("shadow_user_id = ? AND deleted_at IS NULL", shadowUserID).First(&app).Error; err != nil {
		return orm.OpenAPIApp{}, err
	}
	return app, nil
}

func (s *Store) ListAppsByOwner(ctx context.Context, ownerUserID int64) ([]orm.OpenAPIApp, error) {
	var apps []orm.OpenAPIApp
	err := s.db.WithContext(ctx).
		Where("owner_user_id = ? AND deleted_at IS NULL", ownerUserID).
		Order("created_at DESC, app_id DESC").
		Find(&apps).Error
	return apps, err
}

func (s *Store) UpdateApp(ctx context.Context, appID int64, fields map[string]any) (orm.OpenAPIApp, error) {
	fields[columnUpdatedAt] = time.Now()
	result := s.db.WithContext(ctx).Model(&orm.OpenAPIApp{}).
		Where("app_id = ? AND deleted_at IS NULL", appID).Updates(fields)
	if result.Error != nil {
		return orm.OpenAPIApp{}, result.Error
	}
	if result.RowsAffected == 0 {
		if _, err := s.GetApp(ctx, appID); err != nil {
			return orm.OpenAPIApp{}, err
		}
	}
	return s.GetApp(ctx, appID)
}

func (s *Store) SetAppStatus(ctx context.Context, appID int64, status string) (orm.OpenAPIApp, error) {
	return s.UpdateApp(ctx, appID, map[string]any{columnStatus: status})
}

func (s *Store) SoftDeleteApp(ctx context.Context, appID int64, status string) (int64, error) {
	now := time.Now()
	result := s.db.WithContext(ctx).Model(&orm.OpenAPIApp{}).
		Where("app_id = ? AND deleted_at IS NULL", appID).
		Updates(map[string]any{
			columnStatus:    status,
			"deleted_at":    gorm.Expr("COALESCE(deleted_at, ?)", now),
			columnUpdatedAt: now,
		})
	return result.RowsAffected, result.Error
}

func (s *Store) ListAppsByStatus(ctx context.Context, statuses []string) ([]orm.OpenAPIApp, error) {
	var apps []orm.OpenAPIApp
	err := s.db.WithContext(ctx).
		Where("status IN ? AND deleted_at IS NULL", statuses).
		Order("updated_at ASC, app_id ASC").
		Find(&apps).Error
	return apps, err
}

func (s *Store) IncrementPolicyVersion(ctx context.Context, appID int64) (int64, error) {
	var app orm.OpenAPIApp
	err := s.db.WithContext(ctx).Raw(`
UPDATE openapi_apps
SET policy_version = policy_version + 1, updated_at = NOW()
WHERE app_id = ? AND deleted_at IS NULL
RETURNING app_id, policy_version`, appID).Scan(&app).Error
	if err != nil {
		return 0, err
	}
	if app.AppID == 0 {
		return 0, ErrNotFound
	}
	return app.PolicyVersion, nil
}

type WebhookTarget struct {
	AppID        int64
	ShadowUserID int64
	Kind         string
	URL          string
	SecretHash   string
	Events       []byte
	Conditions   []byte
	InstalledAt  time.Time
}

// ListWebhookTargets returns enabled webhooks of active apps installed in a
// conversation at or before archivedAt.
func (s *Store) ListWebhookTargets(ctx context.Context, conversationID int64, archivedAt time.Time) ([]WebhookTarget, error) {
	var rows []WebhookTarget
	err := s.db.WithContext(ctx).Raw(`
SELECT a.app_id, a.owner_user_id, a.policy_version, a.shadow_user_id, a.kind, w.url, w.secret_hash,
       w.events::text AS events, w.conditions::text AS conditions, i.installed_at
FROM openapi_installations i
JOIN openapi_apps a ON a.app_id = i.app_id
JOIN openapi_webhooks w ON w.app_id = a.app_id
WHERE i.conversation_id = ?
  AND i.status = 'active'
  AND i.installed_at <= ?
  AND a.status = 'active'
  AND a.deleted_at IS NULL
  AND w.enabled = TRUE
ORDER BY a.app_id ASC`, conversationID, archivedAt).Scan(&rows).Error
	return rows, err
}

func (s *Store) ListLiveInstallations(ctx context.Context, appID int64) ([]orm.OpenAPIInstallation, error) {
	var rows []orm.OpenAPIInstallation
	err := s.db.WithContext(ctx).
		Where("app_id = ? AND status IN ?", appID, []string{
			orm.InstallationPending, orm.InstallationActive, orm.InstallationRevoking, orm.InstallationError,
		}).
		Order("created_at DESC, id DESC").Find(&rows).Error
	return rows, err
}

func (s *Store) ListAllInstallations(ctx context.Context, appID int64) ([]orm.OpenAPIInstallation, error) {
	var rows []orm.OpenAPIInstallation
	err := s.db.WithContext(ctx).Where("app_id = ?", appID).Order("created_at DESC, id DESC").Find(&rows).Error
	return rows, err
}

func (s *Store) GetLiveInstallation(ctx context.Context, appID, conversationID int64) (orm.OpenAPIInstallation, error) {
	var row orm.OpenAPIInstallation
	err := s.db.WithContext(ctx).
		Where("app_id = ? AND conversation_id = ? AND status IN ?", appID, conversationID, []string{
			orm.InstallationPending, orm.InstallationActive, orm.InstallationRevoking,
		}).Order("id DESC").First(&row).Error
	return row, err
}

func (s *Store) GetActiveInstallation(ctx context.Context, appID, conversationID int64) (orm.OpenAPIInstallation, error) {
	var row orm.OpenAPIInstallation
	err := s.db.WithContext(ctx).
		Where("app_id = ? AND conversation_id = ? AND status = ?", appID, conversationID, orm.InstallationActive).
		Order("id DESC").First(&row).Error
	return row, err
}

func (s *Store) CreateInstallation(ctx context.Context, row orm.OpenAPIInstallation) (orm.OpenAPIInstallation, error) {
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return orm.OpenAPIInstallation{}, err
	}
	return row, nil
}

func (s *Store) UpdateInstallationStatus(ctx context.Context, id int64, status, lastError string, revokedAt *time.Time) (orm.OpenAPIInstallation, error) {
	fields := map[string]any{columnStatus: status, columnLastError: lastError, columnUpdatedAt: time.Now()}
	if revokedAt != nil {
		fields[columnRevokedAt] = revokedAt
	}
	result := s.db.WithContext(ctx).Model(&orm.OpenAPIInstallation{}).
		Where("id = ?", id).Updates(fields)
	if result.Error != nil {
		return orm.OpenAPIInstallation{}, result.Error
	}
	var row orm.OpenAPIInstallation
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		return orm.OpenAPIInstallation{}, err
	}
	return row, nil
}

func (s *Store) ListInstallationsByStatus(ctx context.Context, statuses []string) ([]orm.OpenAPIInstallation, error) {
	var rows []orm.OpenAPIInstallation
	err := s.db.WithContext(ctx).Where("status IN ?", statuses).Order("updated_at ASC, id ASC").Find(&rows).Error
	return rows, err
}

func (s *Store) MarkInstallationRevoked(ctx context.Context, id int64, status, lastError string) (orm.OpenAPIInstallation, error) {
	now := time.Now()
	return s.UpdateInstallationStatus(ctx, id, status, lastError, &now)
}

// ActivateInstallation marks a pending installation active and sets installed_at
// to the activation instant used by the event delivery filter.
func (s *Store) ActivateInstallation(ctx context.Context, id int64, installedAt time.Time) (orm.OpenAPIInstallation, error) {
	result := s.db.WithContext(ctx).Model(&orm.OpenAPIInstallation{}).Where("id = ?", id).Updates(map[string]any{
		columnStatus:    orm.InstallationActive,
		"installed_at":  installedAt,
		columnLastError: "",
		columnUpdatedAt: time.Now(),
	})
	if result.Error != nil {
		return orm.OpenAPIInstallation{}, result.Error
	}
	var row orm.OpenAPIInstallation
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		return orm.OpenAPIInstallation{}, err
	}
	return row, nil
}
