package dao

import (
	"context"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"gorm.io/gorm/clause"
)

func (s *Store) ListPolicies(ctx context.Context, appID int64) ([]orm.OpenAPIPolicy, error) {
	var rows []orm.OpenAPIPolicy
	err := s.db.WithContext(ctx).Where("app_id = ? AND enabled = TRUE", appID).
		Order("priority DESC, id ASC").Find(&rows).Error
	return rows, err
}

// ReplacePolicies swaps the full rule set for an app and increments the app's
// policy version in the same transaction.
func (s *Store) ReplacePolicies(ctx context.Context, appID, updatedBy int64, rules []orm.OpenAPIPolicy) (int64, error) {
	var version int64
	err := s.WithTx(ctx, func(tx *Store) error {
		if err := tx.db.WithContext(ctx).Where("app_id = ?", appID).Delete(&orm.OpenAPIPolicy{}).Error; err != nil {
			return err
		}
		if len(rules) > 0 {
			for i := range rules {
				rules[i].AppID = appID
				rules[i].UpdatedBy = updatedBy
				rules[i].Enabled = true
			}
			if err := tx.db.WithContext(ctx).Create(&rules).Error; err != nil {
				return err
			}
		}
		var err error
		version, err = tx.IncrementPolicyVersion(ctx, appID)
		return err
	})
	return version, err
}

func (s *Store) GetWebhook(ctx context.Context, appID int64) (orm.OpenAPIWebhook, error) {
	var row orm.OpenAPIWebhook
	if err := s.db.WithContext(ctx).Where("app_id = ?", appID).First(&row).Error; err != nil {
		return orm.OpenAPIWebhook{}, err
	}
	return row, nil
}

func (s *Store) UpsertWebhook(ctx context.Context, row orm.OpenAPIWebhook) (orm.OpenAPIWebhook, error) {
	now := time.Now()
	row.UpdatedAt = now
	if row.CreatedAt.IsZero() {
		row.CreatedAt = now
	}
	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "app_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"url":           row.URL,
			"secret_hash":   row.SecretHash,
			"events":        row.Events,
			"conditions":    row.Conditions,
			"enabled":       row.Enabled,
			columnUpdatedAt: now,
		}),
	}).Create(&row).Error
	if err != nil {
		return orm.OpenAPIWebhook{}, err
	}
	return s.GetWebhook(ctx, row.AppID)
}

func (s *Store) DeleteWebhook(ctx context.Context, appID int64) (int64, error) {
	result := s.db.WithContext(ctx).Where("app_id = ?", appID).Delete(&orm.OpenAPIWebhook{})
	return result.RowsAffected, result.Error
}
