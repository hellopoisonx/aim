package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/livekit/protocol/auth"
	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/webhook"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	rtcdao "github.com/hellopoisonx/aim/app/rtc/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

const (
	testWebhookKey    = "test-webhook-key"
	testWebhookSecret = "test-webhook-secret-long-enough"
)

func signWebhook(t *testing.T, event *livekit.WebhookEvent, key, secret string) ([]byte, string) {
	t.Helper()
	body, err := protojson.Marshal(event)
	require.NoError(t, err)
	sum := sha256.Sum256(body)
	digest := base64.StdEncoding.EncodeToString(sum[:])
	authToken, err := auth.NewAccessToken(key, secret).
		SetSha256(digest).
		SetValidFor(time.Minute).
		ToJWT()
	require.NoError(t, err)
	return body, authToken
}

func TestLiveKitWebhookVerifier(t *testing.T) {
	verifier := NewLiveKitWebhookVerifier(testWebhookKey, testWebhookSecret)
	event := &livekit.WebhookEvent{
		Id:        "evt-room-started",
		Event:     webhook.EventRoomStarted,
		CreatedAt: 1_800_000_000,
		Room:      &livekit.Room{Name: "aim-call-1", Sid: "RM_1"},
	}
	body, authToken := signWebhook(t, event, testWebhookKey, testWebhookSecret)

	got, err := verifier.Receive(context.Background(), body, authToken)
	require.NoError(t, err)
	require.Equal(t, "evt-room-started", got.GetId())
	require.Equal(t, webhook.EventRoomStarted, got.GetEvent())
	require.Equal(t, "aim-call-1", got.GetRoom().GetName())
	require.Equal(t, "RM_1", got.GetRoom().GetSid())

	// Tampering with the raw body invalidates the SHA256 claim.
	tampered := append(append([]byte{}, body...), ' ')
	_, err = verifier.Receive(context.Background(), tampered, authToken)
	require.ErrorIs(t, err, webhook.ErrInvalidChecksum)

	// Missing Authorization header and foreign-key/secret signatures are rejected.
	_, err = verifier.Receive(context.Background(), body, "")
	require.Error(t, err)
	_, otherToken := signWebhook(t, event, testWebhookKey, "wrong-secret")
	_, err = verifier.Receive(context.Background(), body, otherToken)
	require.Error(t, err)
	_, otherKeyToken := signWebhook(t, event, "other-key", testWebhookSecret)
	_, err = verifier.Receive(context.Background(), body, otherKeyToken)
	require.Error(t, err)

	_, err = verifier.Receive(context.Background(), make([]byte, MaxWebhookBodyBytes+1), authToken)
	require.Error(t, err)
}

func TestHandleWebhookLifecycleIdempotencyAndOrdering(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	svc.verifier = NewLiveKitWebhookVerifier(testWebhookKey, testWebhookSecret)
	ctx := context.Background()

	call, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)
	authA, err := svc.JoinCall(ctx, call.ID, 1, "device-a")
	require.NoError(t, err)
	authB, err := svc.JoinCall(ctx, call.ID, 2, "device-b")
	require.NoError(t, err)
	identityA := store.participants[authA.ParticipantID].Identity
	identityB := store.participants[authB.ParticipantID].Identity
	roomSID := store.calls[call.ID].LiveKitRoomSID

	// room_started is verified and recorded idempotently.
	roomStarted := &livekit.WebhookEvent{
		Id: "evt-room-started", Event: webhook.EventRoomStarted, CreatedAt: now.Unix(),
		Room: &livekit.Room{Name: call.RoomName, Sid: roomSID},
	}
	body, authToken := signWebhook(t, roomStarted, testWebhookKey, testWebhookSecret)
	res, err := svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.Equal(t, "evt-room-started", res.EventID)
	require.False(t, res.Duplicate)
	res, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.True(t, res.Duplicate)

	// participant_joined promotes the registered participant and shows in GET.
	joinedAt := now.Add(2 * time.Second)
	joinedEvent := &livekit.WebhookEvent{
		Id: "evt-join-a", Event: webhook.EventParticipantJoined, CreatedAt: joinedAt.Unix(),
		Room:        &livekit.Room{Name: call.RoomName, Sid: roomSID},
		Participant: &livekit.ParticipantInfo{Identity: identityA, JoinedAtMs: joinedAt.UnixMilli()},
	}
	body, authToken = signWebhook(t, joinedEvent, testWebhookKey, testWebhookSecret)
	res, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.False(t, res.Duplicate)
	require.Equal(t, orm.ParticipantStatusJoined, store.participants[authA.ParticipantID].Status)
	require.Equal(t, joinedAt.UnixMilli(), store.participants[authA.ParticipantID].JoinedAt.UnixMilli())
	current, err := svc.GetCurrentCall(ctx, 7, 1)
	require.NoError(t, err)
	require.Len(t, current.Participants, 1)
	require.Equal(t, authA.ParticipantID, current.Participants[0].ID)

	// Duplicate delivery is idempotent and returns duplicate=true.
	res, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.True(t, res.Duplicate)

	// A stale participant_left (older than joined) is recorded but cannot roll back.
	staleLeft := &livekit.WebhookEvent{
		Id: "evt-left-a-stale", Event: webhook.EventParticipantLeft, CreatedAt: now.Add(time.Second).Unix(),
		Room:        &livekit.Room{Name: call.RoomName, Sid: roomSID},
		Participant: &livekit.ParticipantInfo{Identity: identityA},
	}
	body, authToken = signWebhook(t, staleLeft, testWebhookKey, testWebhookSecret)
	res, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.False(t, res.Duplicate)
	require.Equal(t, orm.ParticipantStatusJoined, store.participants[authA.ParticipantID].Status)

	// A newer participant_left applies; a later joined event cannot resurrect.
	leftEvent := &livekit.WebhookEvent{
		Id: "evt-left-a", Event: webhook.EventParticipantLeft, CreatedAt: now.Add(3 * time.Second).Unix(),
		Room:        &livekit.Room{Name: call.RoomName, Sid: roomSID},
		Participant: &livekit.ParticipantInfo{Identity: identityA},
	}
	body, authToken = signWebhook(t, leftEvent, testWebhookKey, testWebhookSecret)
	_, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusLeft, store.participants[authA.ParticipantID].Status)

	lateJoin := &livekit.WebhookEvent{
		Id: "evt-join-a-late", Event: webhook.EventParticipantJoined, CreatedAt: now.Add(4 * time.Second).Unix(),
		Room:        &livekit.Room{Name: call.RoomName, Sid: roomSID},
		Participant: &livekit.ParticipantInfo{Identity: identityA, JoinedAtMs: now.Add(4 * time.Second).UnixMilli()},
	}
	body, authToken = signWebhook(t, lateJoin, testWebhookKey, testWebhookSecret)
	_, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusLeft, store.participants[authA.ParticipantID].Status)

	// participant_joined for B, then room_finished ends the call and closes B.
	joinB := &livekit.WebhookEvent{
		Id: "evt-join-b", Event: webhook.EventParticipantJoined, CreatedAt: now.Add(5 * time.Second).Unix(),
		Room:        &livekit.Room{Name: call.RoomName, Sid: roomSID},
		Participant: &livekit.ParticipantInfo{Identity: identityB, JoinedAt: now.Add(5 * time.Second).Unix()},
	}
	body, authToken = signWebhook(t, joinB, testWebhookKey, testWebhookSecret)
	_, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.Equal(t, orm.ParticipantStatusJoined, store.participants[authB.ParticipantID].Status)

	roomFinished := &livekit.WebhookEvent{
		Id: "evt-room-finished", Event: webhook.EventRoomFinished, CreatedAt: now.Add(6 * time.Second).Unix(),
		Room:          &livekit.Room{Name: call.RoomName, Sid: roomSID},
		RoomEndReason: livekit.RoomEndReason_ROOM_END_IDLE_TIMEOUT,
	}
	body, authToken = signWebhook(t, roomFinished, testWebhookKey, testWebhookSecret)
	_, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.Equal(t, orm.CallStatusEnded, store.calls[call.ID].Status)
	require.Equal(t, "livekit_idle_timeout", store.calls[call.ID].EndedReason)
	require.Equal(t, orm.ParticipantStatusLeft, store.participants[authB.ParticipantID].Status)

	// Another room_finished event cannot overwrite the original end reason.
	secondFinish := &livekit.WebhookEvent{
		Id: "evt-room-finished-2", Event: webhook.EventRoomFinished, CreatedAt: now.Add(7 * time.Second).Unix(),
		Room:          &livekit.Room{Name: call.RoomName, Sid: roomSID},
		RoomEndReason: livekit.RoomEndReason_ROOM_END_API_DELETE,
	}
	body, authToken = signWebhook(t, secondFinish, testWebhookKey, testWebhookSecret)
	_, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.Equal(t, "livekit_idle_timeout", store.calls[call.ID].EndedReason)
}

func TestHandleWebhookExplicitEndReasonPreserved(t *testing.T) {
	now := time.Date(2026, 1, 2, 5, 0, 0, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	svc.verifier = NewLiveKitWebhookVerifier(testWebhookKey, testWebhookSecret)
	ctx := context.Background()

	call, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)
	_, err = svc.EndCall(ctx, call.ID, 1)
	require.NoError(t, err)
	require.Equal(t, "creator_ended", store.calls[call.ID].EndedReason)

	finished := &livekit.WebhookEvent{
		Id: "evt-finish-after-end", Event: webhook.EventRoomFinished, CreatedAt: now.Add(2 * time.Second).Unix(),
		Room:          &livekit.Room{Name: call.RoomName, Sid: store.calls[call.ID].LiveKitRoomSID},
		RoomEndReason: livekit.RoomEndReason_ROOM_END_IDLE_TIMEOUT,
	}
	body, authToken := signWebhook(t, finished, testWebhookKey, testWebhookSecret)
	_, err = svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.Equal(t, "creator_ended", store.calls[call.ID].EndedReason)
}

func TestHandleWebhookRejectsInvalidMappingAndSignature(t *testing.T) {
	now := time.Date(2026, 1, 2, 6, 0, 0, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	svc.verifier = NewLiveKitWebhookVerifier(testWebhookKey, testWebhookSecret)
	ctx := context.Background()

	// Bad signature.
	_, err := svc.HandleWebhook(ctx, []byte(`{"event":"room_started"}`), "not-a-jwt")
	requireBizCode(t, err, errorx.CodeRTCWebhookInvalid)
	_, err = svc.HandleWebhook(ctx, []byte{}, "not-a-jwt")
	requireBizCode(t, err, errorx.CodeRTCWebhookInvalid)
	_, err = svc.HandleWebhook(ctx, []byte("{}"), "")
	requireBizCode(t, err, errorx.CodeRTCWebhookInvalid)

	event := &livekit.WebhookEvent{
		Id: "evt-unknown-room", Event: webhook.EventRoomStarted, CreatedAt: now.Unix(),
		Room: &livekit.Room{Name: "unknown-room", Sid: "RM_unknown"},
	}
	body, authToken := signWebhook(t, event, testWebhookKey, testWebhookSecret)
	_, err = svc.HandleWebhook(ctx, body, authToken)
	requireBizCode(t, err, errorx.CodeBadInput)

	call, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)
	mismatch := &livekit.WebhookEvent{
		Id: "evt-mismatch", Event: webhook.EventRoomStarted, CreatedAt: now.Unix(),
		Room: &livekit.Room{Name: call.RoomName, Sid: "RM_wrong"},
	}
	body, authToken = signWebhook(t, mismatch, testWebhookKey, testWebhookSecret)
	_, err = svc.HandleWebhook(ctx, body, authToken)
	requireBizCode(t, err, errorx.CodeBadInput)

	// Track events verify and succeed without persisting media detail.
	track := &livekit.WebhookEvent{
		Id: "evt-track", Event: webhook.EventTrackPublished, CreatedAt: now.Unix(),
		Room:        &livekit.Room{Name: call.RoomName, Sid: store.calls[call.ID].LiveKitRoomSID},
		Participant: &livekit.ParticipantInfo{Identity: "unknown-participant"},
		Track:       &livekit.TrackInfo{Sid: "TR_1"},
	}
	body, authToken = signWebhook(t, track, testWebhookKey, testWebhookSecret)
	res, err := svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.Equal(t, "evt-track", res.EventID)
	require.False(t, store.events["evt-track"])
}

func TestHandleWebhookTransactionRollbackAndRetry(t *testing.T) {
	now := time.Date(2026, 1, 2, 7, 0, 0, 0, time.UTC)
	store := newFakeStore()
	rooms := newFakeRoomClient()
	tokens := &fakeTokenIssuer{}
	ids := &fakeIDGenerator{}
	svc := newTestService(&now, store, rooms, tokens, ids)
	svc.verifier = NewLiveKitWebhookVerifier(testWebhookKey, testWebhookSecret)
	ctx := context.Background()

	call, err := svc.StartCall(ctx, 7, 1)
	require.NoError(t, err)
	auth, err := svc.JoinCall(ctx, call.ID, 1, "device-a")
	require.NoError(t, err)
	identity := store.participants[auth.ParticipantID].Identity
	roomSID := store.calls[call.ID].LiveKitRoomSID

	event := &livekit.WebhookEvent{
		Id: "evt-rollback", Event: webhook.EventParticipantJoined, CreatedAt: now.Add(time.Second).Unix(),
		Room:        &livekit.Room{Name: call.RoomName, Sid: roomSID},
		Participant: &livekit.ParticipantInfo{Identity: identity, JoinedAtMs: now.Add(time.Second).UnixMilli()},
	}
	body, authToken := signWebhook(t, event, testWebhookKey, testWebhookSecret)

	// Simulate a transaction failure after the callback's writes: both the
	// event dedupe row and participant status must roll back.
	store.txHook = func(err error) error {
		if err == nil {
			return errors.New("simulated commit failure")
		}
		return err
	}
	_, err = svc.HandleWebhook(ctx, body, authToken)
	requireBizCode(t, err, errorx.CodeInternal)
	require.False(t, store.events["evt-rollback"])
	require.Equal(t, orm.ParticipantStatusJoining, store.participants[auth.ParticipantID].Status)

	// Retry with the same event ID succeeds because the key rolled back too.
	store.txHook = nil
	res, err := svc.HandleWebhook(ctx, body, authToken)
	require.NoError(t, err)
	require.False(t, res.Duplicate)
	require.True(t, store.events["evt-rollback"])
	require.Equal(t, orm.ParticipantStatusJoined, store.participants[auth.ParticipantID].Status)

	// Ensure DAO sentinel remains importable for transaction conflict tests.
	require.False(t, errors.Is(rtcdao.ErrNotFound, rtcdao.ErrConflict))
}
