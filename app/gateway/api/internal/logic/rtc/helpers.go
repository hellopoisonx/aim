package rtc

import (
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	rtcpb "github.com/hellopoisonx/aim/app/rtc/rpc/pb"
)

func callItemFromPB(call *rtcpb.RtcCall) types.RtcCallItem {
	participants := make([]types.RtcParticipantItem, 0, len(call.GetParticipants()))
	for _, p := range call.GetParticipants() {
		participants = append(participants, types.RtcParticipantItem{
			ParticipantId: p.GetId(),
			UserId:        p.GetUserId(),
			Status:        p.GetStatus(),
			JoinedAt:      p.GetJoinedAt(),
			LeftAt:        p.GetLeftAt(),
		})
	}
	return types.RtcCallItem{
		CallId:          call.GetId(),
		ConversationId:  call.GetConversationId(),
		RoomName:        call.GetRoomName(),
		CreatedBy:       call.GetCreatedBy(),
		Status:          call.GetStatus(),
		CreatedAt:       call.GetCreatedAt(),
		StartedAt:       call.GetStartedAt(),
		EndedAt:         call.GetEndedAt(),
		EndedReason:     call.GetEndedReason(),
		MaxParticipants: call.GetMaxParticipants(),
		Participants:    participants,
	}
}
