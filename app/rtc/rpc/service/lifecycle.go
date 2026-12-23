package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zeromicro/go-zero/core/logc"

	rtcdao "github.com/hellopoisonx/aim/app/rtc/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

func (s *Service) StartCall(ctx context.Context, conversationID, userID int64) (Call, error) {
	if conversationID <= 0 || userID <= 0 {
		return Call{}, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id and user_id are required and must be positive")
	}
	if err := s.ensureMember(ctx, conversationID, userID); err != nil {
		return Call{}, err
	}

	callID, err := s.nextID(ctx, "generate call id")
	if err != nil {
		return Call{}, err
	}
	now := s.now()
	call := orm.RtcCall{
		ID:              callID,
		ConversationID:  conversationID,
		RoomName:        fmt.Sprintf("aim-call-%d", callID),
		CreatedBy:       userID,
		Status:          orm.CallStatusStarting,
		CreatedAt:       now,
		MaxParticipants: int32(s.cfg.MaxParticipants), //nolint:gosec // normalizeConfig caps to int32 range.
	}
	created, err := s.store.CreateCall(ctx, call)
	if err != nil {
		if errors.Is(err, rtcdao.ErrDuplicateKey) {
			return Call{}, errorx.NewCodeError(errorx.CodeRTCCallAlreadyActive, "call already active for this conversation")
		}
		return Call{}, internalErr(ctx, "create call row", err)
	}

	room, err := s.rooms.CreateRoom(ctx, RoomSpec{
		Name:             created.RoomName,
		EmptyTimeout:     s.cfg.EmptyTimeout,
		DepartureTimeout: s.cfg.DepartureTimeout,
		MaxParticipants:  uint32(created.MaxParticipants), //nolint:gosec // stored as positive int32.
	})
	if err != nil {
		if _, failErr := s.store.FailCall(ctx, created.ID, s.now(), "create_room_failed"); failErr != nil {
			logc.Alert(ctx, fmt.Sprintf("rtc failed to mark call %d failed after create error: %v", created.ID, failErr))
		}
		return Call{}, internalErr(ctx, "create livekit room", err)
	}

	startedAt := room.CreatedAt
	if startedAt.IsZero() {
		startedAt = s.now()
	}
	activated, err := s.store.ActivateCall(ctx, created.ID, startedAt, room.SID)
	if err != nil {
		s.compensateDeleteRoom(ctx, created.RoomName)
		if _, failErr := s.store.FailCall(ctx, created.ID, s.now(), "activate_failed"); failErr != nil {
			logc.Alert(ctx, fmt.Sprintf("rtc failed to mark call %d failed after activation error: %v", created.ID, failErr))
		}
		return Call{}, internalErr(ctx, "activate call", err)
	}
	return toCall(activated, nil), nil
}

func (s *Service) compensateDeleteRoom(ctx context.Context, roomName string) {
	compCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.rooms.DeleteRoom(compCtx, roomName); err != nil {
		logc.Alert(ctx, fmt.Sprintf("rtc failed to compensate delete room %s: %v", roomName, err))
	}
}

func (s *Service) GetCurrentCall(ctx context.Context, conversationID, userID int64) (Call, error) {
	if conversationID <= 0 || userID <= 0 {
		return Call{}, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id and user_id are required and must be positive")
	}
	if err := s.ensureMember(ctx, conversationID, userID); err != nil {
		return Call{}, err
	}
	call, err := s.store.GetLiveCallByConversation(ctx, conversationID)
	if err != nil {
		if errors.Is(err, rtcdao.ErrNotFound) {
			return Call{}, errorx.NewCodeError(errorx.CodeRTCCallNotFound, "no active call for this conversation")
		}
		return Call{}, internalErr(ctx, "load current call", err)
	}
	participants, err := s.store.ListJoinedParticipants(ctx, call.ID)
	if err != nil {
		return Call{}, internalErr(ctx, "list joined participants", err)
	}
	return toCall(call, participants), nil
}

func (s *Service) JoinCall(ctx context.Context, callID, userID int64, deviceID string) (JoinAuthorization, error) {
	if callID <= 0 || userID <= 0 {
		return JoinAuthorization{}, errorx.NewCodeError(errorx.CodeBadInput, "call_id and user_id are required and must be positive")
	}
	call, err := s.store.GetCallByID(ctx, callID)
	if err != nil {
		if errors.Is(err, rtcdao.ErrNotFound) {
			return JoinAuthorization{}, errorx.NewCodeError(errorx.CodeRTCCallNotFound, "call not found")
		}
		return JoinAuthorization{}, internalErr(ctx, "load call", err)
	}
	// Check membership before exposing call lifecycle state to non-members.
	if err := s.ensureMember(ctx, call.ConversationID, userID); err != nil {
		return JoinAuthorization{}, err
	}
	if call.Status != orm.CallStatusActive {
		return JoinAuthorization{}, errorx.NewCodeError(errorx.CodeRTCCallNotActive, "call is not active")
	}

	rooms, err := s.rooms.ListRooms(ctx, []string{call.RoomName})
	if err != nil {
		return JoinAuthorization{}, internalErr(ctx, "calibrate livekit room", err)
	}
	var remoteRoom *RoomInfo
	for i := range rooms {
		if rooms[i].Name == call.RoomName {
			remoteRoom = &rooms[i]
			break
		}
	}
	if remoteRoom == nil {
		if _, finishErr := s.store.FinishCall(ctx, call.ID, s.now(), "room_not_found"); finishErr != nil && !errors.Is(finishErr, rtcdao.ErrConflict) {
			logc.Alert(ctx, fmt.Sprintf("rtc failed to converge call %d after missing room: %v", call.ID, finishErr))
		}
		return JoinAuthorization{}, errorx.NewCodeError(errorx.CodeRTCCallNotActive, "call is not active")
	}
	if call.LiveKitRoomSID != "" && remoteRoom.SID != call.LiveKitRoomSID {
		return JoinAuthorization{}, errorx.NewCodeError(errorx.CodeRTCCallNotActive, "call room mapping mismatch")
	}
	if call.LiveKitRoomSID == "" && remoteRoom.SID != "" {
		if updated, recordErr := s.store.RecordRoomStarted(ctx, call.ID, remoteRoom.SID, s.now()); recordErr == nil {
			call = updated
		} else {
			logc.Alert(ctx, fmt.Sprintf("rtc failed to record room sid for call %d: %v", call.ID, recordErr))
		}
	}

	participantID, err := s.nextID(ctx, "generate participant id")
	if err != nil {
		return JoinAuthorization{}, err
	}
	identity := s.newID()
	if identity == "" {
		return JoinAuthorization{}, internalErr(ctx, "generate participant identity", errors.New("empty identity"))
	}
	now := s.now()
	if _, err := s.store.CreateParticipant(ctx, orm.RtcParticipant{
		ID:        participantID,
		CallID:    call.ID,
		UserID:    userID,
		DeviceID:  deviceID,
		Identity:  identity,
		Status:    orm.ParticipantStatusJoining,
		CreatedAt: now,
	}); err != nil {
		return JoinAuthorization{}, internalErr(ctx, "create participant", err)
	}

	token, expiresAt, err := s.tokens.IssueJoinToken(ctx, call.RoomName, identity, s.cfg.TokenTTL)
	if err != nil {
		if _, finishErr := s.store.MarkParticipantLeftByID(ctx, participantID, s.now()); finishErr != nil {
			logc.Alert(ctx, fmt.Sprintf("rtc failed to close participant %d after token failure: %v", participantID, finishErr))
		}
		return JoinAuthorization{}, internalErr(ctx, "issue livekit token", err)
	}

	return JoinAuthorization{
		CallID:        call.ID,
		ParticipantID: participantID,
		LiveKitURL:    s.cfg.PublicWSURL,
		RoomName:      call.RoomName,
		Token:         token,
		ExpiresAt:     expiresAt,
	}, nil
}

func (s *Service) LeaveCall(ctx context.Context, callID, userID, participantID int64) (LeaveResult, error) {
	if callID <= 0 || userID <= 0 || participantID <= 0 {
		return LeaveResult{}, errorx.NewCodeError(errorx.CodeBadInput, "call_id, user_id and participant_id are required and must be positive")
	}
	call, err := s.store.GetCallByID(ctx, callID)
	if err != nil {
		if errors.Is(err, rtcdao.ErrNotFound) {
			return LeaveResult{}, errorx.NewCodeError(errorx.CodeRTCCallNotFound, "call not found")
		}
		return LeaveResult{}, internalErr(ctx, "load call", err)
	}
	participant, err := s.store.GetParticipantByID(ctx, participantID)
	if err != nil {
		if errors.Is(err, rtcdao.ErrNotFound) {
			return LeaveResult{}, errorx.NewCodeError(errorx.CodeRTCParticipantNotFound, "participant not found")
		}
		return LeaveResult{}, internalErr(ctx, "load participant", err)
	}
	if participant.CallID != call.ID || participant.UserID != userID {
		return LeaveResult{}, errorx.NewCodeError(errorx.CodeRTCParticipantForbidden, "participant does not belong to caller")
	}
	if participant.Status == orm.ParticipantStatusLeft {
		leftAt := s.now()
		if participant.LeftAt != nil {
			leftAt = *participant.LeftAt
		}
		return LeaveResult{CallID: call.ID, ParticipantID: participant.ID, LeftAt: leftAt}, nil
	}

	if err := s.rooms.RemoveParticipant(ctx, call.RoomName, participant.Identity); err != nil {
		return LeaveResult{}, internalErr(ctx, "remove livekit participant", err)
	}
	leftAt := s.now()
	rows, err := s.store.MarkParticipantLeftByID(ctx, participant.ID, leftAt)
	if err != nil {
		return LeaveResult{}, internalErr(ctx, "mark participant left", err)
	}
	if rows == 0 {
		latest, getErr := s.store.GetParticipantByID(ctx, participant.ID)
		if getErr != nil {
			return LeaveResult{}, internalErr(ctx, "reload participant", getErr)
		}
		if latest.Status != orm.ParticipantStatusLeft {
			return LeaveResult{}, internalErr(ctx, "mark participant left", errors.New("participant remained non-left after remote removal"))
		}
		if latest.LeftAt != nil {
			leftAt = *latest.LeftAt
		}
	}
	return LeaveResult{CallID: call.ID, ParticipantID: participant.ID, LeftAt: leftAt}, nil
}

func (s *Service) EndCall(ctx context.Context, callID, userID int64) (EndResult, error) {
	if callID <= 0 || userID <= 0 {
		return EndResult{}, errorx.NewCodeError(errorx.CodeBadInput, "call_id and user_id are required and must be positive")
	}
	call, err := s.store.GetCallByID(ctx, callID)
	if err != nil {
		if errors.Is(err, rtcdao.ErrNotFound) {
			return EndResult{}, errorx.NewCodeError(errorx.CodeRTCCallNotFound, "call not found")
		}
		return EndResult{}, internalErr(ctx, "load call", err)
	}
	if err := s.ensureMember(ctx, call.ConversationID, userID); err != nil {
		return EndResult{}, err
	}
	if call.CreatedBy != userID {
		return EndResult{}, errorx.NewCodeError(errorx.CodeRTCOnlyInitiatorCanEnd, "only the call initiator can end the call")
	}

	if call.Status == orm.CallStatusEnded {
		return endResultFromCall(call), nil
	}
	if call.Status != orm.CallStatusStarting && call.Status != orm.CallStatusActive {
		return EndResult{}, errorx.NewCodeError(errorx.CodeRTCCallNotActive, "call is not active")
	}

	if err := s.rooms.DeleteRoom(ctx, call.RoomName); err != nil {
		return EndResult{}, internalErr(ctx, "delete livekit room", err)
	}
	ended, err := s.store.FinishCall(ctx, call.ID, s.now(), orm.EndReasonCreatorEnded)
	if err != nil {
		if errors.Is(err, rtcdao.ErrConflict) {
			latest, getErr := s.store.GetCallByID(ctx, call.ID)
			if getErr == nil {
				if latest.Status == orm.CallStatusEnded {
					return endResultFromCall(latest), nil
				}
				if latest.Status == orm.CallStatusFailed {
					return EndResult{}, errorx.NewCodeError(errorx.CodeRTCCallNotActive, "call is not active")
				}
			}
		}
		return EndResult{}, internalErr(ctx, "finish call", err)
	}
	return endResultFromCall(ended), nil
}

func endResultFromCall(call orm.RtcCall) EndResult {
	endedAt := time.Time{}
	if call.EndedAt != nil {
		endedAt = *call.EndedAt
	}
	return EndResult{
		CallID:      call.ID,
		Status:      call.Status,
		EndedAt:     endedAt,
		EndedReason: call.EndedReason,
	}
}
