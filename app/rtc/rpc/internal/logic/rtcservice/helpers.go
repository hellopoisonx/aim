package rtcservicelogic

import (
	"time"

	"github.com/hellopoisonx/aim/app/rtc/rpc/pb"
	"github.com/hellopoisonx/aim/app/rtc/rpc/service"
)

func unixMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func unixMilliPtr(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return unixMilli(*t)
}

func callToPB(call service.Call) *pb.RtcCall {
	participants := make([]*pb.RtcParticipant, 0, len(call.Participants))
	for _, p := range call.Participants {
		participants = append(participants, &pb.RtcParticipant{
			Id:       p.ID,
			UserId:   p.UserID,
			Status:   p.Status,
			JoinedAt: unixMilliPtr(p.JoinedAt),
			LeftAt:   unixMilliPtr(p.LeftAt),
		})
	}
	return &pb.RtcCall{
		Id:              call.ID,
		ConversationId:  call.ConversationID,
		RoomName:        call.RoomName,
		CreatedBy:       call.CreatedBy,
		Status:          call.Status,
		CreatedAt:       unixMilli(call.CreatedAt),
		StartedAt:       unixMilliPtr(call.StartedAt),
		EndedAt:         unixMilliPtr(call.EndedAt),
		EndedReason:     call.EndedReason,
		MaxParticipants: call.MaxParticipants,
		Participants:    participants,
	}
}
