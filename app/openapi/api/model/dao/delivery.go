package dao

import (
	"context"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"gorm.io/gorm/clause"
)

type DeliverySeed struct {
	AppID          int64
	EventID        string
	EventType      string
	ConversationID int64
	MessageID      int64
	URL            string
	SecretHash     string
	Payload        []byte
	MaxAttempts    int32
}

// RecordEventAndDeliveries inserts the receipt once and, only when it was new,
// inserts all target deliveries in the same transaction.
func (s *Store) RecordEventAndDeliveries(ctx context.Context, receipt orm.OpenAPIEventReceipt, seeds []DeliverySeed) (int, error) {
	inserted := 0
	err := s.WithTx(ctx, func(tx *Store) error {
		res := tx.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "event_id"}},
			DoNothing: true,
		}).Create(&receipt)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		inserted = 1
		if len(seeds) == 0 {
			return nil
		}
		now := time.Now()
		rows := make([]orm.OpenAPIWebhookDelivery, 0, len(seeds))
		for _, seed := range seeds {
			maxAttempts := seed.MaxAttempts
			if maxAttempts <= 0 {
				maxAttempts = 8
			}
			rows = append(rows, orm.OpenAPIWebhookDelivery{
				AppID:          seed.AppID,
				EventID:        seed.EventID,
				EventType:      seed.EventType,
				ConversationID: seed.ConversationID,
				MessageID:      seed.MessageID,
				URL:            seed.URL,
				SecretHash:     seed.SecretHash,
				Payload:        seed.Payload,
				Status:         orm.DeliveryPending,
				MaxAttempts:    maxAttempts,
				NextAttemptAt:  now,
				CreatedAt:      now,
				UpdatedAt:      now,
			})
		}
		return tx.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "app_id"}, {Name: "event_id"}},
			DoNothing: true,
		}).Create(&rows).Error
	})
	return inserted, err
}

// ClaimDueDeliveries leases due rows using SKIP LOCKED so multiple workers and
// service instances cannot send the same delivery concurrently.
func (s *Store) ClaimDueDeliveries(ctx context.Context, now time.Time, lockDuration time.Duration, limit int) ([]orm.OpenAPIWebhookDelivery, error) {
	if limit <= 0 {
		limit = 20
	}
	lockedUntil := now.Add(lockDuration)
	var rows []orm.OpenAPIWebhookDelivery
	err := s.db.WithContext(ctx).Raw(`
WITH due AS (
    SELECT id
    FROM openapi_webhook_deliveries
    WHERE status IN ('pending', 'retrying')
      AND next_attempt_at <= ?
      AND (locked_until IS NULL OR locked_until <= ?)
    ORDER BY next_attempt_at ASC, id ASC
    FOR UPDATE SKIP LOCKED
    LIMIT ?
)
UPDATE openapi_webhook_deliveries d
SET attempts = d.attempts + 1,
    locked_until = ?,
    updated_at = ?
FROM due
WHERE d.id = due.id
RETURNING d.*`, now, now, limit, lockedUntil, now).Scan(&rows).Error
	return rows, err
}

func (s *Store) FinishDelivery(ctx context.Context, id int64, status, lastError string, nextAttemptAt time.Time, deliveredAt *time.Time) error {
	fields := map[string]any{
		columnStatus:      status,
		columnLastError:   lastError,
		"next_attempt_at": nextAttemptAt,
		"locked_until":    nil,
		columnUpdatedAt:   time.Now(),
	}
	if deliveredAt != nil {
		fields["delivered_at"] = *deliveredAt
	}
	return s.db.WithContext(ctx).Model(&orm.OpenAPIWebhookDelivery{}).Where("id = ?", id).Updates(fields).Error
}

func (s *Store) RequeueDelivery(ctx context.Context, id int64, now time.Time) error {
	return s.db.WithContext(ctx).Model(&orm.OpenAPIWebhookDelivery{}).Where("id = ?", id).Updates(map[string]any{
		columnStatus:      orm.DeliveryPending,
		"attempts":        0,
		"next_attempt_at": now,
		"locked_until":    nil,
		columnLastError:   "",
		columnUpdatedAt:   now,
	}).Error
}

func (s *Store) ListDeliveriesByEvent(ctx context.Context, eventID string) ([]orm.OpenAPIWebhookDelivery, error) {
	var rows []orm.OpenAPIWebhookDelivery
	err := s.db.WithContext(ctx).Where("event_id = ?", eventID).Order("id ASC").Find(&rows).Error
	return rows, err
}
