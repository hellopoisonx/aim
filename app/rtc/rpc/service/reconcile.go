package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zeromicro/go-zero/core/logc"

	rtcdao "github.com/hellopoisonx/aim/app/rtc/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
)

// Reconcile converges AIM state with LiveKit after lost webhooks or process
// restarts. A failure on one call is reported but does not block other calls.
func (s *Service) Reconcile(ctx context.Context) error {
	now := s.now()
	if _, err := s.store.FailStaleStartingCalls(ctx, now.Add(-s.cfg.StartingTimeout), now, "starting_timeout"); err != nil {
		return fmt.Errorf("rtc reconcile stale starting calls: %w", err)
	}
	if _, err := s.store.FailStaleJoiningParticipants(ctx, now.Add(-s.cfg.JoiningTimeout), now); err != nil {
		return fmt.Errorf("rtc reconcile stale joining participants: %w", err)
	}

	calls, err := s.store.ListLiveCalls(ctx)
	if err != nil {
		return fmt.Errorf("rtc reconcile list live calls: %w", err)
	}

	var errs []error
	for _, call := range calls {
		if call.Status != orm.CallStatusActive {
			continue
		}
		if err := s.reconcileCall(ctx, call, now); err != nil {
			errs = append(errs, fmt.Errorf("call %d: %w", call.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) reconcileCall(ctx context.Context, call orm.RtcCall, now time.Time) error {
	rooms, err := s.rooms.ListRooms(ctx, []string{call.RoomName})
	if err != nil {
		return fmt.Errorf("list livekit rooms: %w", err)
	}
	var remoteRoom *RoomInfo
	for i := range rooms {
		if rooms[i].Name == call.RoomName {
			remoteRoom = &rooms[i]
			break
		}
	}
	if remoteRoom == nil {
		if _, err := s.store.FinishCall(ctx, call.ID, now, "room_not_found"); err != nil && !errors.Is(err, rtcdao.ErrConflict) {
			return fmt.Errorf("finish missing call: %w", err)
		}
		return nil
	}
	if call.LiveKitRoomSID != "" && remoteRoom.SID != call.LiveKitRoomSID {
		if _, err := s.store.FinishCall(ctx, call.ID, now, "room_mapping_mismatch"); err != nil && !errors.Is(err, rtcdao.ErrConflict) {
			return fmt.Errorf("finish mismatched call: %w", err)
		}
		return nil
	}

	remoteParticipants, err := s.rooms.ListParticipants(ctx, call.RoomName)
	if err != nil {
		return fmt.Errorf("list livekit participants: %w", err)
	}
	remoteByIdentity := make(map[string]RemoteParticipant, len(remoteParticipants))
	for _, p := range remoteParticipants {
		remoteByIdentity[p.Identity] = p
	}

	participants, err := s.store.ListLiveParticipants(ctx, call.ID)
	if err != nil {
		return fmt.Errorf("list local participants: %w", err)
	}
	for _, participant := range participants {
		remote, present := remoteByIdentity[participant.Identity]
		if !present {
			if participant.Status == orm.ParticipantStatusJoined {
				if _, err := s.store.MarkParticipantLeftByID(ctx, participant.ID, now); err != nil {
					return fmt.Errorf("close participant %d: %w", participant.ID, err)
				}
			}
			continue
		}
		if participant.Status == orm.ParticipantStatusJoining {
			joinedAt := remote.JoinedAt
			if joinedAt.IsZero() {
				joinedAt = now
			}
			if _, err := s.store.MarkParticipantJoinedByWebhook(ctx, participant.Identity, now, joinedAt); err != nil {
				return fmt.Errorf("promote participant %d: %w", participant.ID, err)
			}
		}
	}
	return nil
}

func (s *Service) RunReconciler(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if err := s.Reconcile(ctx); err != nil {
		logc.Alert(ctx, fmt.Sprintf("rtc reconcile failed: %v", err))
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Reconcile(ctx); err != nil {
				logc.Alert(ctx, fmt.Sprintf("rtc reconcile failed: %v", err))
			}
		}
	}
}
