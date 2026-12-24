package dao

import (
	"context"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
)

func (s *Store) CreateCredential(ctx context.Context, row orm.OpenAPICredential) (orm.OpenAPICredential, error) {
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return orm.OpenAPICredential{}, err
	}
	return row, nil
}

func (s *Store) GetCredential(ctx context.Context, appID, credentialID int64) (orm.OpenAPICredential, error) {
	var row orm.OpenAPICredential
	if err := s.db.WithContext(ctx).
		Where("app_id = ? AND credential_id = ?", appID, credentialID).First(&row).Error; err != nil {
		return orm.OpenAPICredential{}, err
	}
	return row, nil
}

func (s *Store) GetCredentialByHash(ctx context.Context, hash string) (orm.OpenAPICredential, error) {
	var row orm.OpenAPICredential
	if err := s.db.WithContext(ctx).Where("credential_hash = ?", hash).First(&row).Error; err != nil {
		return orm.OpenAPICredential{}, err
	}
	return row, nil
}

func (s *Store) ListCredentials(ctx context.Context, appID int64) ([]orm.OpenAPICredential, error) {
	var rows []orm.OpenAPICredential
	err := s.db.WithContext(ctx).Where("app_id = ?", appID).Order("created_at DESC, credential_id DESC").Find(&rows).Error
	return rows, err
}

func (s *Store) RevokeCredential(ctx context.Context, appID, credentialID int64) (int64, error) {
	now := time.Now()
	result := s.db.WithContext(ctx).Model(&orm.OpenAPICredential{}).
		Where("app_id = ? AND credential_id = ? AND revoked_at IS NULL", appID, credentialID).
		Updates(map[string]any{columnRevokedAt: now, columnUpdatedAt: now})
	return result.RowsAffected, result.Error
}

func (s *Store) RevokeAllCredentials(ctx context.Context, appID int64) (int64, error) {
	now := time.Now()
	result := s.db.WithContext(ctx).Model(&orm.OpenAPICredential{}).
		Where("app_id = ? AND revoked_at IS NULL", appID).
		Updates(map[string]any{columnRevokedAt: now, columnUpdatedAt: now})
	return result.RowsAffected, result.Error
}

func (s *Store) UpdateCredential(ctx context.Context, appID, credentialID int64, fields map[string]any) (orm.OpenAPICredential, error) {
	fields[columnUpdatedAt] = time.Now()
	result := s.db.WithContext(ctx).Model(&orm.OpenAPICredential{}).
		Where("app_id = ? AND credential_id = ?", appID, credentialID).Updates(fields)
	if result.Error != nil {
		return orm.OpenAPICredential{}, result.Error
	}
	return s.GetCredential(ctx, appID, credentialID)
}

// RotateCredential creates the replacement and revokes the old row atomically.
func (s *Store) RotateCredential(ctx context.Context, oldCredentialID int64, replacement orm.OpenAPICredential) (orm.OpenAPICredential, error) {
	var created orm.OpenAPICredential
	err := s.WithTx(ctx, func(tx *Store) error {
		now := time.Now()
		res := tx.db.WithContext(ctx).Model(&orm.OpenAPICredential{}).
			Where("credential_id = ? AND revoked_at IS NULL", oldCredentialID).
			Updates(map[string]any{columnRevokedAt: now, columnUpdatedAt: now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrConflict
		}
		if err := tx.db.WithContext(ctx).Create(&replacement).Error; err != nil {
			return err
		}
		created = replacement
		return nil
	})
	return created, err
}
