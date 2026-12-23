package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/webhook"
	"github.com/zeromicro/go-zero/core/logc"

	rtcdao "github.com/hellopoisonx/aim/app/rtc/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

// WebhookResult reports the verified LiveKit event id and whether it was a
// duplicate delivery that did not change state.
type WebhookResult struct {
	EventID   string
	EventType string
	Duplicate bool
}

// HandleWebhook verifies a LiveKit webhook and converges AIM call/participant
// state in one database transaction together with the event idempotency key.
func (s *Service) HandleWebhook(ctx context.Context, rawBody []byte, authorization string) (WebhookResult, error) {
	if len(rawBody) == 0 || len(rawBody) > MaxWebhookBodyBytes || strings.TrimSpace(authorization) == "" {
		return WebhookResult{}, errorx.NewCodeError(errorx.CodeRTCWebhookInvalid, "invalid livekit webhook")
	}
	if s.verifier == nil {
		return WebhookResult{}, internalErr(ctx, "verify livekit webhook", errors.New("webhook verifier not configured"))
	}
	event, err := s.verifier.Receive(ctx, rawBody, authorization)
	if err != nil {
		logc.Alert(ctx, fmt.Sprintf("rtc rejected livekit webhook: %v", err))
		return WebhookResult{}, errorx.NewCodeError(errorx.CodeRTCWebhookInvalid, "invalid livekit webhook")
	}
	if event.GetId() == "" || event.GetEvent() == "" {
		return WebhookResult{}, errorx.NewCodeError(errorx.CodeRTCWebhookInvalid, "invalid livekit webhook")
	}

	result := WebhookResult{EventID: event.GetId(), EventType: event.GetEvent()}
	switch event.GetEvent() {
	case webhook.EventTrackPublished, webhook.EventTrackUnpublished:
		// Phase one verifies but deliberately does not store media track detail.
		return result, nil
	case webhook.EventRoomStarted, webhook.EventRoomFinished,
		webhook.EventParticipantJoined, webhook.EventParticipantLeft:
	default:
		// Other signed LiveKit events (egress/ingress/agent) are acknowledged
		// without affecting the call control plane.
		return result, nil
	}

	room := event.GetRoom()
	if room == nil || room.GetName() == "" {
		return WebhookResult{}, errorx.NewCodeError(errorx.CodeBadInput, "livekit webhook missing room")
	}
	call, err := s.store.GetCallByRoomName(ctx, room.GetName())
	if err != nil {
		if errors.Is(err, rtcdao.ErrNotFound) {
			return WebhookResult{}, errorx.NewCodeError(errorx.CodeBadInput, "unknown livekit room")
		}
		return WebhookResult{}, internalErr(ctx, "lookup webhook room", err)
	}
	if call.LiveKitRoomSID != "" && room.GetSid() != "" && call.LiveKitRoomSID != room.GetSid() {
		return WebhookResult{}, errorx.NewCodeError(errorx.CodeBadInput, "livekit room mapping mismatch")
	}

	var participantIdentity string
	if event.GetEvent() == webhook.EventParticipantJoined || event.GetEvent() == webhook.EventParticipantLeft {
		participant := event.GetParticipant()
		if participant == nil || participant.GetIdentity() == "" {
			return WebhookResult{}, errorx.NewCodeError(errorx.CodeRTCWebhookInvalid, "livekit webhook missing participant identity")
		}
		participantIdentity = participant.GetIdentity()
	}

	now := s.now()
	eventAt := webhookEventTime(event, now)
	joinedAt := participantJoinedAt(event.GetParticipant(), eventAt)
	endedReason := roomEndReason(event.GetRoomEndReason())

	err = s.store.WithTx(ctx, func(tx Store) error {
		inserted, insertErr := tx.RecordWebhookEvent(ctx, orm.RtcWebhookEvent{
			EventID:    event.GetId(),
			CallID:     call.ID,
			EventType:  event.GetEvent(),
			ReceivedAt: now,
		})
		if insertErr != nil {
			return insertErr
		}
		if !inserted {
			result.Duplicate = true
			return nil
		}

		switch event.GetEvent() {
		case webhook.EventRoomStarted:
			_, err := tx.RecordRoomStarted(ctx, call.ID, room.GetSid(), eventAt)
			return err
		case webhook.EventRoomFinished:
			_, err := tx.FinishCall(ctx, call.ID, eventAt, endedReason)
			if errors.Is(err, rtcdao.ErrConflict) {
				// A concurrent terminal transition (e.g. failed call) is not
				// reverted by a late room_finished event.
				return nil
			}
			return err
		case webhook.EventParticipantJoined:
			_, err := tx.MarkParticipantJoinedByWebhook(ctx, participantIdentity, eventAt, joinedAt)
			return err
		case webhook.EventParticipantLeft:
			_, err := tx.MarkParticipantLeftByWebhook(ctx, participantIdentity, eventAt, eventAt)
			return err
		default:
			return nil
		}
	})
	if err != nil {
		return WebhookResult{}, internalErr(ctx, "apply livekit webhook", err)
	}
	return result, nil
}

func webhookEventTime(event *livekit.WebhookEvent, fallback time.Time) time.Time {
	if event.GetCreatedAt() > 0 {
		return time.Unix(event.GetCreatedAt(), 0).UTC()
	}
	return fallback
}

func participantJoinedAt(participant *livekit.ParticipantInfo, fallback time.Time) time.Time {
	if participant == nil {
		return fallback
	}
	if participant.GetJoinedAtMs() > 0 {
		return time.UnixMilli(participant.GetJoinedAtMs()).UTC()
	}
	if participant.GetJoinedAt() > 0 {
		return time.Unix(participant.GetJoinedAt(), 0).UTC()
	}
	return fallback
}

func roomEndReason(reason livekit.RoomEndReason) string {
	switch reason {
	case livekit.RoomEndReason_ROOM_END_API_DELETE:
		return orm.EndReasonLiveKitAPIDelete
	case livekit.RoomEndReason_ROOM_END_IDLE_TIMEOUT:
		return "livekit_idle_timeout"
	case livekit.RoomEndReason_ROOM_END_SERVER_SHUTDOWN:
		return "livekit_server_shutdown"
	case livekit.RoomEndReason_ROOM_END_SUPERSEDED:
		return "livekit_superseded"
	case livekit.RoomEndReason_ROOM_END_OPEN_FAILED:
		return "livekit_open_failed"
	default:
		return "room_finished"
	}
}
