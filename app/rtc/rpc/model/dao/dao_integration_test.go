package dao

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/gormdb"
)

const testRtcDSNEnv = "AIM_TEST_RTC_POSTGRES_DSN"

func openRtcTestStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv(testRtcDSNEnv)
	if dsn == "" {
		t.Skipf("%s is not set", testRtcDSNEnv)
	}
	db, err := gormdb.Open(dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	applyRtcMigrations(t, db)
	require.NoError(t, db.Exec("TRUNCATE TABLE rtc_participants, rtc_calls, rtc_webhook_events RESTART IDENTITY CASCADE").Error)
	return New(db)
}

func applyRtcMigrations(t testing.TB, db *gorm.DB) {
	t.Helper()
	path := filepath.Join("..", "migrations", "001_rtc_calls.sql")
	sqlBytes, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(sqlBytes)).Error)
}

func tms(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func newCall(id, conv, creator int64, now time.Time) orm.RtcCall {
	return orm.RtcCall{
		ID:              id,
		ConversationID:  conv,
		RoomName:        fmt.Sprintf("aim-call-%d", id),
		CreatedBy:       creator,
		Status:          orm.CallStatusStarting,
		CreatedAt:       now,
		MaxParticipants: 50,
	}
}

func TestIntegrationMigrationIdempotentAndOneLiveCall(t *testing.T) {
	store := openRtcTestStore(t)
	ctx := context.Background()
	// Re-running the migration script must be safe for Compose.
	applyRtcMigrations(t, store.DB())

	now := tms(1_800_000_000_000)
	first, err := store.CreateCall(ctx, newCall(1, 10, 100, now))
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusStarting, first.Status)

	// A second starting/active row for the same conversation violates the
	// partial unique index.
	_, err = store.CreateCall(ctx, newCall(2, 10, 200, now.Add(time.Millisecond)))
	require.ErrorIs(t, err, ErrDuplicateKey)

	live, err := store.GetLiveCallByConversation(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), live.ID)

	activated, err := store.ActivateCall(ctx, 1, now.Add(2*time.Second), "RM_sid")
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusActive, activated.Status)
	require.Equal(t, "RM_sid", activated.LiveKitRoomSID)
	require.NotNil(t, activated.StartedAt)

	// Still active, so the partial unique index still blocks another call.
	_, err = store.CreateCall(ctx, newCall(3, 10, 300, now.Add(3*time.Second)))
	require.ErrorIs(t, err, ErrDuplicateKey)

	// Explicit end is terminal and preserves its reason on a later room_finished.
	ended, err := store.FinishCall(ctx, 1, now.Add(10*time.Second), "creator_ended")
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusEnded, ended.Status)
	require.Equal(t, "creator_ended", ended.EndedReason)
	endedAgain, err := store.FinishCall(ctx, 1, now.Add(20*time.Second), "room_finished")
	require.NoError(t, err)
	require.Equal(t, "creator_ended", endedAgain.EndedReason)
	require.Equal(t, ended.EndedAt, endedAgain.EndedAt)

	// Once ended, a fresh call for the same conversation is allowed.
	next, err := store.CreateCall(ctx, orm.RtcCall{
		ID: 4, ConversationID: 10, RoomName: "aim-call-4", CreatedBy: 200,
		Status: orm.CallStatusStarting, CreatedAt: now.Add(30 * time.Second), MaxParticipants: 50,
	})
	require.NoError(t, err)
	require.Equal(t, int64(4), next.ID)

	// A failed starting call does not block a replacement either.
	_, err = store.FailCall(ctx, 4, now.Add(31*time.Second), "create_room_failed")
	require.NoError(t, err)
	_, err = store.FailCall(ctx, 4, now.Add(32*time.Second), "retry")
	require.NoError(t, err)
	_, err = store.CreateCall(ctx, orm.RtcCall{
		ID: 5, ConversationID: 10, RoomName: "aim-call-5", CreatedBy: 200,
		Status: orm.CallStatusStarting, CreatedAt: now.Add(33 * time.Second), MaxParticipants: 50,
	})
	require.NoError(t, err)

	// RecordRoomStarted fills metadata without changing active/starting state.
	started, err := store.RecordRoomStarted(ctx, 5, "RM_5", now.Add(34*time.Second))
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusStarting, started.Status)
	require.Equal(t, "RM_5", started.LiveKitRoomSID)

	// A racing API_DELETE webhook reason must yield to the explicit creator end.
	_, err = store.ActivateCall(ctx, 5, now.Add(35*time.Second), "RM_5")
	require.NoError(t, err)
	_, err = store.FinishCall(ctx, 5, now.Add(36*time.Second), orm.EndReasonLiveKitAPIDelete)
	require.NoError(t, err)
	explicit, err := store.FinishCall(ctx, 5, now.Add(37*time.Second), orm.EndReasonCreatorEnded)
	require.NoError(t, err)
	require.Equal(t, orm.EndReasonCreatorEnded, explicit.EndedReason)
	afterLateEvent, err := store.FinishCall(ctx, 5, now.Add(38*time.Second), orm.EndReasonLiveKitAPIDelete)
	require.NoError(t, err)
	require.Equal(t, orm.EndReasonCreatorEnded, afterLateEvent.EndedReason)
}

func TestIntegrationWebhookDedupParticipantOrderingAndOwnershipFields(t *testing.T) {
	store := openRtcTestStore(t)
	ctx := context.Background()

	now := tms(1_800_000_100_000)
	_, err := store.CreateCall(ctx, newCall(100, 50, 1, now))
	require.NoError(t, err)
	_, err = store.ActivateCall(ctx, 100, now, "RM_100")
	require.NoError(t, err)

	p1, err := store.CreateParticipant(ctx, orm.RtcParticipant{
		ID: 1001, CallID: 100, UserID: 1, DeviceID: "device-a", Identity: "uuid-a",
		Status: orm.ParticipantStatusJoining, CreatedAt: now,
	})
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusJoining, p1.Status)
	// Identity uniqueness is enforced by the database.
	_, err = store.CreateParticipant(ctx, orm.RtcParticipant{
		ID: 1002, CallID: 100, UserID: 2, DeviceID: "device-b", Identity: "uuid-a",
		Status: orm.ParticipantStatusJoining, CreatedAt: now,
	})
	require.ErrorIs(t, err, ErrDuplicateKey)

	// Webhook event ID is the idempotency key.
	inserted, err := store.RecordWebhookEvent(ctx, orm.RtcWebhookEvent{
		EventID: "evt-join", CallID: 100, EventType: "participant_joined", ReceivedAt: now,
	})
	require.NoError(t, err)
	require.True(t, inserted)
	inserted, err = store.RecordWebhookEvent(ctx, orm.RtcWebhookEvent{
		EventID: "evt-join", CallID: 100, EventType: "participant_joined", ReceivedAt: now,
	})
	require.NoError(t, err)
	require.False(t, inserted)

	// Joined at t+2s; a stale left event at t+1s must not change state.
	rows, err := store.MarkParticipantJoinedByWebhook(ctx, "uuid-a", now.Add(2*time.Second), now.Add(2*time.Second))
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	rows, err = store.MarkParticipantLeftByWebhook(ctx, "uuid-a", now.Add(time.Second), now.Add(time.Second))
	require.NoError(t, err)
	require.Zero(t, rows)
	got, err := store.GetParticipantByIdentity(ctx, "uuid-a")
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusJoined, got.Status)

	// A newer left event applies and is terminal: a later joined event cannot
	// resurrect the participant.
	rows, err = store.MarkParticipantLeftByWebhook(ctx, "uuid-a", now.Add(3*time.Second), now.Add(3*time.Second))
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	rows, err = store.MarkParticipantJoinedByWebhook(ctx, "uuid-a", now.Add(4*time.Second), now.Add(4*time.Second))
	require.NoError(t, err)
	require.Zero(t, rows)
	got, err = store.GetParticipantByIdentity(ctx, "uuid-a")
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusLeft, got.Status)
	require.NotNil(t, got.LeftAt)

	// A second participant remains joined until explicit leave, which is
	// idempotent and preserves ownership fields for service authorization.
	p2, err := store.CreateParticipant(ctx, orm.RtcParticipant{
		ID: 1003, CallID: 100, UserID: 2, DeviceID: "device-b", Identity: "uuid-b",
		Status: orm.ParticipantStatusJoining, CreatedAt: now,
	})
	require.NoError(t, err)
	rows, err = store.MarkParticipantJoinedByWebhook(ctx, "uuid-b", now.Add(5*time.Second), now.Add(5*time.Second))
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	rows, err = store.MarkParticipantLeftByID(ctx, p2.ID, now.Add(6*time.Second))
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	rows, err = store.MarkParticipantLeftByID(ctx, p2.ID, now.Add(7*time.Second))
	require.NoError(t, err)
	require.Zero(t, rows)
	got, err = store.GetParticipantByID(ctx, p2.ID)
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusLeft, got.Status)
	require.Equal(t, p2.UserID, got.UserID)
	require.Equal(t, p2.CallID, got.CallID)

	// Room finished ends the call and closes remaining participants.
	p3, err := store.CreateParticipant(ctx, orm.RtcParticipant{
		ID: 1004, CallID: 100, UserID: 1, DeviceID: "device-a2", Identity: "uuid-c",
		Status: orm.ParticipantStatusJoining, CreatedAt: now,
	})
	require.NoError(t, err)
	_, err = store.MarkParticipantJoinedByWebhook(ctx, p3.Identity, now.Add(8*time.Second), now.Add(8*time.Second))
	require.NoError(t, err)
	rows, err = store.MarkParticipantJoinedByWebhook(ctx, "unregistered", now.Add(8*time.Second), now.Add(8*time.Second))
	require.NoError(t, err)
	require.Zero(t, rows)

	ended, err := store.FinishCall(ctx, 100, now.Add(9*time.Second), "room_finished")
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusEnded, ended.Status)
	require.Equal(t, "room_finished", ended.EndedReason)
	got, err = store.GetParticipantByID(ctx, p3.ID)
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusLeft, got.Status)
	require.NotNil(t, got.LeftAt)

	joined, err := store.ListJoinedParticipants(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, joined)
}

func TestIntegrationStaleCleanup(t *testing.T) {
	store := openRtcTestStore(t)
	ctx := context.Background()

	old := tms(1_800_000_200_000)
	_, err := store.CreateCall(ctx, newCall(200, 60, 1, old))
	require.NoError(t, err)
	rows, err := store.FailStaleStartingCalls(ctx, old.Add(time.Minute), old.Add(2*time.Minute), "starting_timeout")
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	call, err := store.GetCallByID(ctx, 200)
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusFailed, call.Status)

	// A fresh active call is not touched by stale starting cleanup.
	_, err = store.CreateCall(ctx, orm.RtcCall{
		ID: 201, ConversationID: 61, RoomName: "aim-call-201", CreatedBy: 1,
		Status: orm.CallStatusStarting, CreatedAt: old, MaxParticipants: 50,
	})
	require.NoError(t, err)
	_, err = store.ActivateCall(ctx, 201, old, "RM_201")
	require.NoError(t, err)
	rows, err = store.FailStaleStartingCalls(ctx, old.Add(time.Minute), old.Add(2*time.Minute), "starting_timeout")
	require.NoError(t, err)
	require.Zero(t, rows)

	// Stale joining participants close exactly once.
	_, err = store.CreateParticipant(ctx, orm.RtcParticipant{
		ID: 2001, CallID: 201, UserID: 1, DeviceID: "d", Identity: "stale-uuid",
		Status: orm.ParticipantStatusJoining, CreatedAt: old,
	})
	require.NoError(t, err)
	rows, err = store.FailStaleJoiningParticipants(ctx, old.Add(time.Minute), old.Add(2*time.Minute))
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	got, err := store.GetParticipantByID(ctx, 2001)
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusLeft, got.Status)
	require.NotNil(t, got.LeftAt)

	// Unknown state transition is a conflict rather than silent overwrite.
	_, err = store.ActivateCall(ctx, 200, old.Add(3*time.Minute), "RM_fail")
	require.True(t, errors.Is(err, ErrConflict))
}

func TestIntegrationConcurrentFinishCallCreatorReasonWins(t *testing.T) {
	store := openRtcTestStore(t)
	ctx := context.Background()
	now := tms(1_800_000_300_000)

	for i := 0; i < 20; i++ {
		id := int64(5000 + i)
		conv := int64(6000 + i)
		_, err := store.CreateCall(ctx, newCall(id, conv, 1, now))
		require.NoError(t, err)
		_, err = store.ActivateCall(ctx, id, now, "RM_concurrent")
		require.NoError(t, err)

		start := make(chan struct{})
		var wg sync.WaitGroup
		var creatorErr, webhookErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, creatorErr = store.FinishCall(ctx, id, now.Add(time.Second), orm.EndReasonCreatorEnded)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, webhookErr = store.FinishCall(ctx, id, now.Add(time.Second), orm.EndReasonLiveKitAPIDelete)
		}()
		close(start)
		wg.Wait()
		require.NoError(t, creatorErr)
		require.NoError(t, webhookErr)

		got, err := store.GetCallByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, orm.CallStatusEnded, got.Status)
		require.Equal(t, orm.EndReasonCreatorEnded, got.EndedReason, "iteration %d", i)
	}
}
