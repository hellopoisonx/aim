// Package dao is the GORM data-access layer for the aim_rtc database.
package dao

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
)

const (
	columnStatus      = "status"
	columnEndedAt     = "ended_at"
	columnEndedReason = "ended_reason"
	columnLeftAt      = "left_at"
)

var (
	ErrNotFound     = gorm.ErrRecordNotFound
	ErrDuplicateKey = gorm.ErrDuplicatedKey
	// ErrConflict indicates a state transition was rejected because the row is
	// no longer in the expected state.
	ErrConflict = errors.New("rtc row state conflict")
)

// Store wraps the GORM handle for RTC tables.
type Store struct {
	db *gorm.DB
}

func New(db *gorm.DB) *Store {
	return &Store{db: db}
}

func (s *Store) DB() *gorm.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *Store) WithTx(ctx context.Context, fn func(tx *Store) error) error {
	if s == nil || s.db == nil {
		return errors.New("rtc dao: database is not configured")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&Store{db: tx})
	})
}

// CreateCall inserts a new call row. The partial unique index on live calls
// surfaces as ErrDuplicateKey when another starting/active call exists.
func (s *Store) CreateCall(ctx context.Context, call orm.RtcCall) (orm.RtcCall, error) {
	if err := s.db.WithContext(ctx).Create(&call).Error; err != nil {
		return orm.RtcCall{}, err
	}
	return call, nil
}
func (s *Store) GetCallByRoomName(ctx context.Context, roomName string) (orm.RtcCall, error) {
	var call orm.RtcCall
	if err := s.db.WithContext(ctx).Where("room_name = ?", roomName).First(&call).Error; err != nil {
		return orm.RtcCall{}, err
	}
	return call, nil
}

func (s *Store) GetCallByID(ctx context.Context, id int64) (orm.RtcCall, error) {
	var call orm.RtcCall
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&call).Error; err != nil {
		return orm.RtcCall{}, err
	}
	return call, nil
}

func (s *Store) GetLiveCallByConversation(ctx context.Context, conversationID int64) (orm.RtcCall, error) {
	var call orm.RtcCall
	err := s.db.WithContext(ctx).
		Where("conversation_id = ? AND status IN ?", conversationID, []string{orm.CallStatusStarting, orm.CallStatusActive}).
		Order("created_at DESC, id DESC").
		First(&call).Error
	if err != nil {
		return orm.RtcCall{}, err
	}
	return call, nil
}

func (s *Store) ListLiveCalls(ctx context.Context) ([]orm.RtcCall, error) {
	var calls []orm.RtcCall
	if err := s.db.WithContext(ctx).
		Where("status IN ?", []string{orm.CallStatusStarting, orm.CallStatusActive}).
		Order("created_at ASC, id ASC").
		Find(&calls).Error; err != nil {
		return nil, err
	}
	return calls, nil
}

// ActivateCall moves a starting call to active and stores the LiveKit room
// identity returned by CreateRoom.
func (s *Store) ActivateCall(ctx context.Context, id int64, startedAt time.Time, roomSID string) (orm.RtcCall, error) {
	res := s.db.WithContext(ctx).Model(&orm.RtcCall{}).
		Where("id = ? AND status = ?", id, orm.CallStatusStarting).
		Updates(map[string]any{
			columnStatus:       orm.CallStatusActive,
			"started_at":       gorm.Expr("COALESCE(started_at, ?)", startedAt),
			"livekit_room_sid": gorm.Expr("CASE WHEN livekit_room_sid = '' THEN ? ELSE livekit_room_sid END", roomSID),
		})
	if res.Error != nil {
		return orm.RtcCall{}, res.Error
	}
	if res.RowsAffected == 0 {
		call, err := s.GetCallByID(ctx, id)
		if err != nil {
			return orm.RtcCall{}, err
		}
		return call, ErrConflict
	}
	return s.GetCallByID(ctx, id)
}

// FailCall moves a still-starting call to failed. Repeating it on an already
// failed row is idempotent; any other terminal state is a conflict.
func (s *Store) FailCall(ctx context.Context, id int64, endedAt time.Time, reason string) (orm.RtcCall, error) {
	res := s.db.WithContext(ctx).Model(&orm.RtcCall{}).
		Where("id = ? AND status = ?", id, orm.CallStatusStarting).
		Updates(map[string]any{
			columnStatus:      orm.CallStatusFailed,
			columnEndedAt:     endedAt,
			columnEndedReason: reason,
		})
	if res.Error != nil {
		return orm.RtcCall{}, res.Error
	}
	if res.RowsAffected == 0 {
		call, err := s.GetCallByID(ctx, id)
		if err != nil {
			return orm.RtcCall{}, err
		}
		if call.Status == orm.CallStatusFailed {
			return call, nil
		}
		return call, ErrConflict
	}
	return s.GetCallByID(ctx, id)
}

// FailStaleStartingCalls fails calls whose remote creation never converged.
func (s *Store) FailStaleStartingCalls(ctx context.Context, cutoff, endedAt time.Time, reason string) (int64, error) {
	res := s.db.WithContext(ctx).Model(&orm.RtcCall{}).
		Where("status = ? AND created_at < ?", orm.CallStatusStarting, cutoff).
		Updates(map[string]any{
			columnStatus:      orm.CallStatusFailed,
			columnEndedAt:     endedAt,
			columnEndedReason: reason,
		})
	return res.RowsAffected, res.Error
}

// RecordRoomStarted fills room metadata from a signed room_started webhook
// without changing the AIM lifecycle status (activation is committed after the
// synchronous CreateRoom call). Terminal rows are never modified.
func (s *Store) RecordRoomStarted(ctx context.Context, id int64, roomSID string, startedAt time.Time) (orm.RtcCall, error) {
	res := s.db.WithContext(ctx).Model(&orm.RtcCall{}).
		Where("id = ? AND status IN ?", id, []string{orm.CallStatusStarting, orm.CallStatusActive}).
		Updates(map[string]any{
			"started_at":       gorm.Expr("COALESCE(started_at, ?)", startedAt),
			"livekit_room_sid": gorm.Expr("CASE WHEN livekit_room_sid = '' THEN ? ELSE livekit_room_sid END", roomSID),
		})
	if res.Error != nil {
		return orm.RtcCall{}, res.Error
	}
	return s.GetCallByID(ctx, id)
}

// FinishCall idempotently moves a starting/active call to ended and marks every
// non-left participant as left. An already-ended call is returned unchanged,
// preserving the original ended_reason from explicit creator end.
func (s *Store) FinishCall(ctx context.Context, id int64, endedAt time.Time, reason string) (orm.RtcCall, error) {
	var result orm.RtcCall
	err := s.WithTx(ctx, func(tx *Store) error {
		var call orm.RtcCall
		if err := tx.db.WithContext(ctx).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", id).
			First(&call).Error; err != nil {
			return err
		}
		if call.Status == orm.CallStatusEnded {
			// LiveKit's API_DELETE webhook may race ahead of the explicit end
			// transaction; the creator's intentional end reason is authoritative.
			if call.EndedReason == orm.EndReasonLiveKitAPIDelete && reason == orm.EndReasonCreatorEnded {
				res := tx.db.WithContext(ctx).Model(&orm.RtcCall{}).
					Where("id = ? AND status = ? AND ended_reason = ?", id, orm.CallStatusEnded, orm.EndReasonLiveKitAPIDelete).
					Update("ended_reason", reason)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected > 0 {
					result, _ = tx.GetCallByID(ctx, id)
					return nil
				}
			}
			result = call
			return nil
		}
		if call.Status != orm.CallStatusStarting && call.Status != orm.CallStatusActive {
			return ErrConflict
		}

		res := tx.db.WithContext(ctx).Model(&orm.RtcCall{}).
			Where("id = ? AND status IN ?", id, []string{orm.CallStatusStarting, orm.CallStatusActive}).
			Updates(map[string]any{
				columnStatus:      orm.CallStatusEnded,
				columnEndedAt:     endedAt,
				columnEndedReason: reason,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrConflict
		}
		if err := tx.MarkAllParticipantsLeft(ctx, id, endedAt); err != nil {
			return err
		}
		stored, err := tx.GetCallByID(ctx, id)
		if err != nil {
			return err
		}
		result = stored
		return nil
	})
	if err != nil {
		return orm.RtcCall{}, err
	}
	return result, nil
}

// CreateParticipant registers one LiveKit connection attempt.
func (s *Store) CreateParticipant(ctx context.Context, participant orm.RtcParticipant) (orm.RtcParticipant, error) {
	if err := s.db.WithContext(ctx).Create(&participant).Error; err != nil {
		return orm.RtcParticipant{}, err
	}
	return participant, nil
}

func (s *Store) GetParticipantByID(ctx context.Context, id int64) (orm.RtcParticipant, error) {
	var participant orm.RtcParticipant
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&participant).Error; err != nil {
		return orm.RtcParticipant{}, err
	}
	return participant, nil
}

func (s *Store) GetParticipantByIdentity(ctx context.Context, identity string) (orm.RtcParticipant, error) {
	var participant orm.RtcParticipant
	if err := s.db.WithContext(ctx).Where("identity = ?", identity).First(&participant).Error; err != nil {
		return orm.RtcParticipant{}, err
	}
	return participant, nil
}

// ListJoinedParticipants returns only participants currently reported joined by
// LiveKit, oldest first.
func (s *Store) ListJoinedParticipants(ctx context.Context, callID int64) ([]orm.RtcParticipant, error) {
	var participants []orm.RtcParticipant
	if err := s.db.WithContext(ctx).
		Where("call_id = ? AND status = ?", callID, orm.ParticipantStatusJoined).
		Order("joined_at ASC NULLS LAST, id ASC").
		Find(&participants).Error; err != nil {
		return nil, err
	}
	return participants, nil
}

// ListLiveParticipants returns joining and joined rows for reconciliation.
func (s *Store) ListLiveParticipants(ctx context.Context, callID int64) ([]orm.RtcParticipant, error) {
	var participants []orm.RtcParticipant
	if err := s.db.WithContext(ctx).
		Where("call_id = ? AND status IN ?", callID, []string{orm.ParticipantStatusJoining, orm.ParticipantStatusJoined}).
		Order("created_at ASC, id ASC").
		Find(&participants).Error; err != nil {
		return nil, err
	}
	return participants, nil
}

// MarkParticipantLeftByID is the explicit LeaveCall transition. It is terminal
// and idempotent; only non-left rows are updated.
func (s *Store) MarkParticipantLeftByID(ctx context.Context, id int64, leftAt time.Time) (int64, error) {
	res := s.db.WithContext(ctx).Model(&orm.RtcParticipant{}).
		Where("id = ? AND status IN ?", id, []string{orm.ParticipantStatusJoining, orm.ParticipantStatusJoined}).
		Updates(map[string]any{
			columnStatus: orm.ParticipantStatusLeft,
			columnLeftAt: gorm.Expr("COALESCE(left_at, ?)", leftAt),
		})
	return res.RowsAffected, res.Error
}

// MarkParticipantJoinedByWebhook applies a participant_joined event only when
// it is not older than the participant's last observed event. A left row is
// terminal and is never resurrected.
func (s *Store) MarkParticipantJoinedByWebhook(ctx context.Context, identity string, eventAt, joinedAt time.Time) (int64, error) {
	res := s.db.WithContext(ctx).Model(&orm.RtcParticipant{}).
		Where("identity = ? AND status IN ?", identity, []string{orm.ParticipantStatusJoining, orm.ParticipantStatusJoined}).
		Where("last_event_at IS NULL OR last_event_at <= ?", eventAt).
		Updates(map[string]any{
			columnStatus:    orm.ParticipantStatusJoined,
			"joined_at":     gorm.Expr("COALESCE(joined_at, ?)", joinedAt),
			"last_event_at": eventAt,
		})
	return res.RowsAffected, res.Error
}

// MarkParticipantLeftByWebhook applies participant_left with the same stale
// event guard and terminal left transition.
func (s *Store) MarkParticipantLeftByWebhook(ctx context.Context, identity string, eventAt, leftAt time.Time) (int64, error) {
	res := s.db.WithContext(ctx).Model(&orm.RtcParticipant{}).
		Where("identity = ? AND status IN ?", identity, []string{orm.ParticipantStatusJoining, orm.ParticipantStatusJoined}).
		Where("last_event_at IS NULL OR last_event_at <= ?", eventAt).
		Updates(map[string]any{
			columnStatus:    orm.ParticipantStatusLeft,
			columnLeftAt:    gorm.Expr("COALESCE(left_at, ?)", leftAt),
			"last_event_at": eventAt,
		})
	return res.RowsAffected, res.Error
}

// MarkAllParticipantsLeft is used when a call ends (explicitly or via
// room_finished).
func (s *Store) MarkAllParticipantsLeft(ctx context.Context, callID int64, leftAt time.Time) error {
	return s.db.WithContext(ctx).Model(&orm.RtcParticipant{}).
		Where("call_id = ? AND status IN ?", callID, []string{orm.ParticipantStatusJoining, orm.ParticipantStatusJoined}).
		Updates(map[string]any{
			columnStatus: orm.ParticipantStatusLeft,
			columnLeftAt: gorm.Expr("COALESCE(left_at, ?)", leftAt),
		}).Error
}

// FailStaleJoiningParticipants closes join intents whose client never reached
// LiveKit within the configured window.
func (s *Store) FailStaleJoiningParticipants(ctx context.Context, cutoff, leftAt time.Time) (int64, error) {
	res := s.db.WithContext(ctx).Model(&orm.RtcParticipant{}).
		Where("status = ? AND created_at < ?", orm.ParticipantStatusJoining, cutoff).
		Updates(map[string]any{
			columnStatus: orm.ParticipantStatusLeft,
			columnLeftAt: gorm.Expr("COALESCE(left_at, ?)", leftAt),
		})
	return res.RowsAffected, res.Error
}

// RecordWebhookEvent inserts the event idempotency key. It returns false when
// the event was already recorded. Callers run this inside the same transaction
// as the state update so a failed update leaves the event eligible for retry.
func (s *Store) RecordWebhookEvent(ctx context.Context, event orm.RtcWebhookEvent) (bool, error) {
	res := s.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "event_id"}},
			DoNothing: true,
		}).
		Create(&event)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}
