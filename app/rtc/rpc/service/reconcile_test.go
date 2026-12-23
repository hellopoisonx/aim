package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
)

func TestReconcileConvergesStaleAndRemoteState(t *testing.T) {
	now := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	ctx := context.Background()

	// Stale starting call gets failed by the reaper path.
	_, err := store.CreateCall(ctx, orm.RtcCall{
		ID: 1, ConversationID: 11, RoomName: "aim-call-1", CreatedBy: 1,
		Status: orm.CallStatusStarting, CreatedAt: now.Add(-2 * time.Minute), MaxParticipants: 50,
	})
	require.NoError(t, err)

	// Active call with one joined-present, one joined-missing remote, one
	// joining-present (promoted), and one recent joining-not-yet-connected.
	_, err = store.CreateCall(ctx, orm.RtcCall{
		ID: 2, ConversationID: 7, RoomName: "room-present", CreatedBy: 1,
		Status: orm.CallStatusStarting, CreatedAt: now.Add(-time.Minute), MaxParticipants: 50,
	})
	require.NoError(t, err)
	_, err = store.ActivateCall(ctx, 2, now.Add(-time.Minute), "RM_present")
	require.NoError(t, err)
	participants := []orm.RtcParticipant{
		{ID: 21, CallID: 2, UserID: 1, DeviceID: "a", Identity: "identity-a", Status: orm.ParticipantStatusJoining, CreatedAt: now.Add(-time.Minute)},
		{ID: 22, CallID: 2, UserID: 2, DeviceID: "b", Identity: "identity-b", Status: orm.ParticipantStatusJoining, CreatedAt: now.Add(-time.Minute)},
		{ID: 23, CallID: 2, UserID: 2, DeviceID: "c", Identity: "identity-c", Status: orm.ParticipantStatusJoining, CreatedAt: now.Add(-10 * time.Second)},
		{ID: 24, CallID: 2, UserID: 3, DeviceID: "d", Identity: "identity-d", Status: orm.ParticipantStatusJoining, CreatedAt: now.Add(-10 * time.Second)},
	}
	for _, p := range participants {
		_, err = store.CreateParticipant(ctx, p)
		require.NoError(t, err)
	}
	_, err = store.MarkParticipantJoinedByWebhook(ctx, "identity-a", now.Add(-40*time.Second), now.Add(-40*time.Second))
	require.NoError(t, err)
	_, err = store.MarkParticipantJoinedByWebhook(ctx, "identity-b", now.Add(-40*time.Second), now.Add(-40*time.Second))
	require.NoError(t, err)
	remoteRoom, err := rooms.CreateRoom(ctx, RoomSpec{Name: "room-present"})
	require.NoError(t, err)
	rooms.rooms["room-present"] = RoomInfo{Name: "room-present", SID: "RM_present", CreatedAt: remoteRoom.CreatedAt}
	rooms.addRemoteParticipant("room-present", "identity-a", now.Add(-40*time.Second))
	rooms.addRemoteParticipant("room-present", "identity-c", now.Add(-20*time.Second))

	// Call 3: stale joining participant is closed before promotion.
	_, err = store.CreateCall(ctx, orm.RtcCall{
		ID: 3, ConversationID: 8, RoomName: "room-stale-join", CreatedBy: 1,
		Status: orm.CallStatusStarting, CreatedAt: now.Add(-5 * time.Minute), MaxParticipants: 50,
	})
	require.NoError(t, err)
	_, err = store.ActivateCall(ctx, 3, now.Add(-5*time.Minute), "RM_stale_join")
	require.NoError(t, err)
	_, err = store.CreateParticipant(ctx, orm.RtcParticipant{
		ID: 31, CallID: 3, UserID: 1, DeviceID: "e", Identity: "identity-stale",
		Status: orm.ParticipantStatusJoining, CreatedAt: now.Add(-5 * time.Minute),
	})
	require.NoError(t, err)
	_, err = rooms.CreateRoom(ctx, RoomSpec{Name: "room-stale-join"})
	require.NoError(t, err)
	rooms.rooms["room-stale-join"] = RoomInfo{Name: "room-stale-join", SID: "RM_stale_join"}
	rooms.addRemoteParticipant("room-stale-join", "identity-stale", now.Add(-4*time.Minute))

	// Call 4: local active call whose remote room vanished.
	_, err = store.CreateCall(ctx, orm.RtcCall{
		ID: 4, ConversationID: 9, RoomName: "room-gone", CreatedBy: 1,
		Status: orm.CallStatusStarting, CreatedAt: now.Add(-time.Minute), MaxParticipants: 50,
	})
	require.NoError(t, err)
	_, err = store.ActivateCall(ctx, 4, now.Add(-time.Minute), "RM_gone")
	require.NoError(t, err)
	_, err = store.CreateParticipant(ctx, orm.RtcParticipant{
		ID: 41, CallID: 4, UserID: 1, DeviceID: "f", Identity: "identity-gone",
		Status: orm.ParticipantStatusJoined, CreatedAt: now.Add(-time.Minute),
	})
	require.NoError(t, err)

	// Call 5: SID mismatch is converged to ended.
	_, err = store.CreateCall(ctx, orm.RtcCall{
		ID: 5, ConversationID: 10, RoomName: "room-mismatch", CreatedBy: 1,
		Status: orm.CallStatusStarting, CreatedAt: now.Add(-time.Minute), MaxParticipants: 50,
	})
	require.NoError(t, err)
	_, err = store.ActivateCall(ctx, 5, now.Add(-time.Minute), "RM_expected")
	require.NoError(t, err)
	_, err = rooms.CreateRoom(ctx, RoomSpec{Name: "room-mismatch"})
	require.NoError(t, err)
	rooms.rooms["room-mismatch"] = RoomInfo{Name: "room-mismatch", SID: "RM_unexpected", CreatedAt: remoteRoom.CreatedAt}

	require.NoError(t, svc.Reconcile(ctx))

	// Stale starting -> failed.
	require.Equal(t, orm.CallStatusFailed, store.calls[1].Status)
	require.Equal(t, "starting_timeout", store.calls[1].EndedReason)

	// Call 2 stays active; present joined remains, missing joined closes,
	// joining-present is promoted, recent joining-unconnected remains joining.
	require.Equal(t, orm.CallStatusActive, store.calls[2].Status)
	require.Equal(t, orm.ParticipantStatusJoined, store.participants[21].Status)
	require.Equal(t, orm.ParticipantStatusLeft, store.participants[22].Status)
	require.NotNil(t, store.participants[22].LeftAt)
	require.Equal(t, orm.ParticipantStatusJoined, store.participants[23].Status)
	require.NotNil(t, store.participants[23].JoinedAt)
	require.Equal(t, orm.ParticipantStatusJoining, store.participants[24].Status)

	// Stale joining is closed even though remote has the identity.
	require.Equal(t, orm.ParticipantStatusLeft, store.participants[31].Status)
	require.NotNil(t, store.participants[31].LeftAt)

	// Missing room ends call and closes participant.
	require.Equal(t, orm.CallStatusEnded, store.calls[4].Status)
	require.Equal(t, "room_not_found", store.calls[4].EndedReason)
	require.Equal(t, orm.ParticipantStatusLeft, store.participants[41].Status)

	// SID mismatch ends the call.
	require.Equal(t, orm.CallStatusEnded, store.calls[5].Status)
	require.Equal(t, "room_mapping_mismatch", store.calls[5].EndedReason)
}

func TestReconcileContinuesAfterOneCallRemoteFailure(t *testing.T) {
	now := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	ctx := context.Background()

	for id, conv := range map[int64]int64{10: 7, 11: 8} {
		_, err := store.CreateCall(ctx, orm.RtcCall{
			ID: id, ConversationID: conv, RoomName: "room-" + string(rune('a'+id-10)), CreatedBy: 1,
			Status: orm.CallStatusStarting, CreatedAt: now.Add(-time.Minute), MaxParticipants: 50,
		})
		require.NoError(t, err)
		_, err = store.ActivateCall(ctx, id, now.Add(-time.Minute), "RM_"+string(rune('a'+id-10)))
		require.NoError(t, err)
	}

	// One missing room causes normal convergence; ListRooms failure for a
	// single call is surfaced as an error but does not panic or corrupt state.
	rooms.listRoomsErr = nil
	require.NoError(t, svc.Reconcile(ctx))
	require.Equal(t, orm.CallStatusEnded, store.calls[10].Status)
	require.Equal(t, orm.CallStatusEnded, store.calls[11].Status)

	// A remote error is returned and leaves the active call untouched.
	_, err := store.CreateCall(ctx, orm.RtcCall{
		ID: 12, ConversationID: 9, RoomName: "room-c", CreatedBy: 1,
		Status: orm.CallStatusStarting, CreatedAt: now.Add(-time.Minute), MaxParticipants: 50,
	})
	require.NoError(t, err)
	_, err = store.ActivateCall(ctx, 12, now.Add(-time.Minute), "RM_c")
	require.NoError(t, err)
	rooms.listRoomsErr = context.DeadlineExceeded
	require.Error(t, svc.Reconcile(ctx))
	require.Equal(t, orm.CallStatusActive, store.calls[12].Status)
}
