package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

func requireBizCode(t *testing.T, err error, code int) {
	t.Helper()
	require.Error(t, err)
	var ce *errorx.CodeError
	require.True(t, errors.As(err, &ce), "expected *errorx.CodeError, got %T", err)
	require.Equal(t, code, ce.Code)
}

func newTestService(now *time.Time, store *fakeStore, rooms *fakeRoomClient, tokens *fakeTokenIssuer, ids *fakeIDGenerator) *Service {
	cfg := Config{
		PublicWSURL:      "ws://127.0.0.1:7880",
		TokenTTL:         5 * time.Minute,
		EmptyTimeout:     300,
		DepartureTimeout: 20,
		MaxParticipants:  50,
		StartingTimeout:  30 * time.Second,
		JoiningTimeout:   2 * time.Minute,
	}
	return New(
		store, rooms, tokens,
		fakeDirectory{members: map[int64][]int64{7: {1, 2, 3}}},
		ids, cfg,
		WithClock(func() time.Time { return *now }),
		WithIdentityGenerator(func() string { return "uuid-" + string(rune('a'+len(store.participants))) }),
	)
}

func TestStartCallLifecycleAndIdempotency(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	ctx := context.Background()

	call, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)
	require.Equal(t, int64(1000), call.ID)
	require.Equal(t, orm.CallStatusActive, call.Status)
	require.Equal(t, int64(1), call.CreatedBy)
	require.Equal(t, "aim-call-1000", call.RoomName)
	require.Len(t, rooms.createSpecs, 1)
	require.Equal(t, RoomSpec{Name: "aim-call-1000", EmptyTimeout: 300, DepartureTimeout: 20, MaxParticipants: 50}, rooms.createSpecs[0])
	require.Equal(t, "RM_1", store.calls[1000].LiveKitRoomSID)

	// Non-member cannot start or query the call.
	_, err = svc.StartCall(ctx, 7, 999)
	requireBizCode(t, err, errorx.CodeRTCNotMember)
	_, err = svc.GetCurrentCall(ctx, 7, 999)
	requireBizCode(t, err, errorx.CodeRTCNotMember)

	// A concurrent/repeated start conflicts with the live call.
	_, err = svc.StartCall(ctx, 7, 2)
	requireBizCode(t, err, errorx.CodeRTCCallAlreadyActive)
	require.Len(t, rooms.createSpecs, 1)

	current, err := svc.GetCurrentCall(ctx, 7, 2)
	require.NoError(t, err)
	require.Equal(t, call.ID, current.ID)
	require.Empty(t, current.Participants)

	// Joining calibrates the remote room and creates independent participants.
	auth1, err := svc.JoinCall(ctx, call.ID, 1, "device-a")
	require.NoError(t, err)
	require.Greater(t, auth1.ParticipantID, int64(1000))
	require.Equal(t, "ws://127.0.0.1:7880", auth1.LiveKitURL)
	require.Equal(t, call.RoomName, auth1.RoomName)
	require.Equal(t, 5*time.Minute, tokens.ttl)
	require.Equal(t, "joining", store.participants[auth1.ParticipantID].Status)
	require.Equal(t, "device-a", store.participants[auth1.ParticipantID].DeviceID)

	auth2, err := svc.JoinCall(ctx, call.ID, 1, "device-b")
	require.NoError(t, err)
	require.NotEqual(t, auth1.ParticipantID, auth2.ParticipantID)
	require.NotEqual(t, store.participants[auth1.ParticipantID].Identity, store.participants[auth2.ParticipantID].Identity)
	require.Len(t, store.participants, 2)

	// GET current shows only participants confirmed joined by LiveKit.
	_, err = store.MarkParticipantJoinedByWebhook(ctx, store.participants[auth1.ParticipantID].Identity, now.Add(time.Second), now.Add(time.Second))
	require.NoError(t, err)
	rooms.addRemoteParticipant(call.RoomName, store.participants[auth1.ParticipantID].Identity, now.Add(time.Second))
	current, err = svc.GetCurrentCall(ctx, 7, 1)
	require.NoError(t, err)
	require.Len(t, current.Participants, 1)
	require.Equal(t, int64(1), current.Participants[0].UserID)
	require.Equal(t, "joined", current.Participants[0].Status)

	// Only the participant owner can leave it; repeated leave is idempotent.
	_, err = svc.LeaveCall(ctx, call.ID, 2, auth1.ParticipantID)
	requireBizCode(t, err, errorx.CodeRTCParticipantForbidden)
	_, err = svc.LeaveCall(ctx, call.ID, 1, 99999)
	requireBizCode(t, err, errorx.CodeRTCParticipantNotFound)
	left, err := svc.LeaveCall(ctx, call.ID, 1, auth1.ParticipantID)
	require.NoError(t, err)
	require.Equal(t, now, left.LeftAt)
	require.Len(t, rooms.removeCalls, 1)
	require.Equal(t, "left", store.participants[auth1.ParticipantID].Status)
	leftAgain, err := svc.LeaveCall(ctx, call.ID, 1, auth1.ParticipantID)
	require.NoError(t, err)
	require.Equal(t, left.LeftAt, leftAgain.LeftAt)
	require.Len(t, rooms.removeCalls, 1)

	// Creator leaving does not end the call.
	current, err = svc.GetCurrentCall(ctx, 7, 1)
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusActive, current.Status)

	// Non-members/other members cannot end; the initiator can.
	_, err = svc.EndCall(ctx, call.ID, 999)
	requireBizCode(t, err, errorx.CodeRTCNotMember)
	_, err = svc.EndCall(ctx, call.ID, 2)
	requireBizCode(t, err, errorx.CodeRTCOnlyInitiatorCanEnd)
	_, err = svc.EndCall(ctx, call.ID, 9999)
	requireBizCode(t, err, errorx.CodeRTCNotMember)
	_, err = svc.EndCall(ctx, 999999, 1)
	requireBizCode(t, err, errorx.CodeRTCCallNotFound)

	now = now.Add(time.Minute)
	ended, err := svc.EndCall(ctx, call.ID, 1)
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusEnded, ended.Status)
	require.Equal(t, "creator_ended", ended.EndedReason)
	require.Len(t, rooms.deleteCalls, 1)
	endedAgain, err := svc.EndCall(ctx, call.ID, 1)
	require.NoError(t, err)
	require.Equal(t, ended.EndedAt, endedAgain.EndedAt)
	require.Len(t, rooms.deleteCalls, 1)
	require.Equal(t, "left", store.participants[auth2.ParticipantID].Status)

	_, err = svc.GetCurrentCall(ctx, 7, 1)
	requireBizCode(t, err, errorx.CodeRTCCallNotFound)
}

func TestStartCallFailureMarksFailedAndSanitizesError(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	rooms.createErr = errors.New("twirp secret upstream detail")
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	ctx := context.Background()

	_, err := svc.StartCall(ctx, 7, 1)
	requireBizCode(t, err, errorx.CodeInternal)
	var ce *errorx.CodeError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, "internal error", ce.Message)
	require.Equal(t, orm.CallStatusFailed, store.calls[1000].Status)
	require.Equal(t, "create_room_failed", store.calls[1000].EndedReason)

	rooms.createErr = nil
	call, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)
	require.Equal(t, int64(1001), call.ID)
	require.Equal(t, orm.CallStatusActive, call.Status)
}

func TestStartCallActivationFailureCompensatesDeleteRoom(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := newFakeStore()
	store.activateErr = errors.New("db activation failed")
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)

	_, err := svc.StartCall(context.Background(), 7, 1)
	requireBizCode(t, err, errorx.CodeInternal)
	require.Equal(t, []string{"aim-call-1000"}, rooms.deleteCalls)
	require.Equal(t, orm.CallStatusFailed, store.calls[1000].Status)
	require.NotContains(t, rooms.rooms, "aim-call-1000")
}

func TestJoinCallRemoteCalibrationAndTokenFailure(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	ctx := context.Background()

	call, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)

	// A missing remote room converges the call to ended and refuses join.
	decoy, err := rooms.CreateRoom(ctx, RoomSpec{Name: call.RoomName})
	require.NoError(t, err)
	require.NotEmpty(t, decoy.SID)
	delete(rooms.rooms, call.RoomName)
	delete(rooms.participants, call.RoomName)

	_, err = svc.JoinCall(ctx, call.ID, 2, "device-b")
	requireBizCode(t, err, errorx.CodeRTCCallNotActive)
	require.Equal(t, orm.CallStatusEnded, store.calls[call.ID].Status)
	require.Equal(t, "room_not_found", store.calls[call.ID].EndedReason)
	require.Empty(t, store.participants)

	// A fresh call whose stored SID disagrees with LiveKit is rejected before token issue.
	call2, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)
	room := rooms.rooms[call2.RoomName]
	room.SID = "RM_other"
	rooms.rooms[call2.RoomName] = room
	_, err = svc.JoinCall(ctx, call2.ID, 2, "device-b")
	requireBizCode(t, err, errorx.CodeRTCCallNotActive)
	require.Equal(t, orm.CallStatusActive, store.calls[call2.ID].Status)
	require.Empty(t, store.participants)

	// Match SID again, but token issuance fails: participant is closed, no token leaks.
	room.SID = store.calls[call2.ID].LiveKitRoomSID
	rooms.rooms[call2.RoomName] = room
	tokens.err = errors.New("signing secret error")
	_, err = svc.JoinCall(ctx, call2.ID, 2, "device-b")
	requireBizCode(t, err, errorx.CodeInternal)
	joined, err := store.ListJoinedParticipants(ctx, call2.ID)
	require.NoError(t, err)
	require.Empty(t, joined)
	live, err := store.ListLiveParticipants(ctx, call2.ID)
	require.NoError(t, err)
	require.Empty(t, live)
	for _, p := range store.participants {
		require.Equal(t, orm.ParticipantStatusLeft, p.Status)
	}
}

func TestLeaveRemoteFailureKeepsParticipantAndRetries(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	ctx := context.Background()

	call, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)
	auth, err := svc.JoinCall(ctx, call.ID, 1, "device-a")
	require.NoError(t, err)

	rooms.removePartErr = errors.New("upstream down")
	_, err = svc.LeaveCall(ctx, call.ID, 1, auth.ParticipantID)
	requireBizCode(t, err, errorx.CodeInternal)
	require.Equal(t, orm.ParticipantStatusJoining, store.participants[auth.ParticipantID].Status)

	rooms.removePartErr = nil
	left, err := svc.LeaveCall(ctx, call.ID, 1, auth.ParticipantID)
	require.NoError(t, err)
	require.False(t, left.LeftAt.IsZero())
	require.Equal(t, orm.ParticipantStatusLeft, store.participants[auth.ParticipantID].Status)
}
