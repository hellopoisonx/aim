package service

import (
	"context"
	"errors"
	"time"

	"github.com/livekit/protocol/auth"
	"github.com/livekit/protocol/livekit"
	lksdk "github.com/livekit/server-sdk-go/v2"
	"github.com/twitchtv/twirp"
)

// LiveKitRoomClient adapts the official LiveKit server SDK to RoomClient.
type LiveKitRoomClient struct {
	room    *lksdk.RoomServiceClient
	timeout time.Duration
}

func NewLiveKitRoomClient(internalURL, apiKey, apiSecret string, timeout time.Duration) (*LiveKitRoomClient, error) {
	api, err := lksdk.NewLiveKitAPI(
		lksdk.WithURL(internalURL),
		lksdk.WithAPIKey(apiKey, apiSecret),
	)
	if err != nil {
		return nil, err
	}
	return &LiveKitRoomClient{room: api.Room(), timeout: timeout}, nil
}

func (c *LiveKitRoomClient) requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if c.timeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, c.timeout)
}

func (c *LiveKitRoomClient) CreateRoom(ctx context.Context, spec RoomSpec) (RoomInfo, error) {
	reqCtx, cancel := c.requestContext(ctx)
	defer cancel()

	room, err := c.room.CreateRoom(reqCtx, &livekit.CreateRoomRequest{
		Name:             spec.Name,
		EmptyTimeout:     spec.EmptyTimeout,
		DepartureTimeout: spec.DepartureTimeout,
		MaxParticipants:  spec.MaxParticipants,
	})
	if err != nil {
		return RoomInfo{}, err
	}
	info := RoomInfo{Name: room.GetName(), SID: room.GetSid()}
	switch {
	case room.GetCreationTimeMs() > 0:
		info.CreatedAt = time.UnixMilli(room.GetCreationTimeMs()).UTC()
	case room.GetCreationTime() > 0:
		info.CreatedAt = time.Unix(room.GetCreationTime(), 0).UTC()
	}
	return info, nil
}

// DeleteRoom treats an already absent room as a successful end/leave outcome.
func (c *LiveKitRoomClient) DeleteRoom(ctx context.Context, room string) error {
	reqCtx, cancel := c.requestContext(ctx)
	defer cancel()

	_, err := c.room.DeleteRoom(reqCtx, &livekit.DeleteRoomRequest{Room: room})
	if isTwirpNotFound(err) {
		return nil
	}
	return err
}

func (c *LiveKitRoomClient) ListRooms(ctx context.Context, names []string) ([]RoomInfo, error) {
	reqCtx, cancel := c.requestContext(ctx)
	defer cancel()

	resp, err := c.room.ListRooms(reqCtx, &livekit.ListRoomsRequest{Names: names})
	if err != nil {
		return nil, err
	}
	rooms := make([]RoomInfo, 0, len(resp.GetRooms()))
	for _, room := range resp.GetRooms() {
		info := RoomInfo{Name: room.GetName(), SID: room.GetSid()}
		switch {
		case room.GetCreationTimeMs() > 0:
			info.CreatedAt = time.UnixMilli(room.GetCreationTimeMs()).UTC()
		case room.GetCreationTime() > 0:
			info.CreatedAt = time.Unix(room.GetCreationTime(), 0).UTC()
		}
		rooms = append(rooms, info)
	}
	return rooms, nil
}

func (c *LiveKitRoomClient) ListParticipants(ctx context.Context, room string) ([]RemoteParticipant, error) {
	reqCtx, cancel := c.requestContext(ctx)
	defer cancel()

	resp, err := c.room.ListParticipants(reqCtx, &livekit.ListParticipantsRequest{Room: room})
	if err != nil {
		return nil, err
	}
	participants := make([]RemoteParticipant, 0, len(resp.GetParticipants()))
	for _, p := range resp.GetParticipants() {
		item := RemoteParticipant{Identity: p.GetIdentity()}
		switch {
		case p.GetJoinedAtMs() > 0:
			item.JoinedAt = time.UnixMilli(p.GetJoinedAtMs()).UTC()
		case p.GetJoinedAt() > 0:
			item.JoinedAt = time.Unix(p.GetJoinedAt(), 0).UTC()
		}
		participants = append(participants, item)
	}
	return participants, nil
}

// RemoveParticipant treats an already absent participant as a successful leave.
func (c *LiveKitRoomClient) RemoveParticipant(ctx context.Context, room, identity string) error {
	reqCtx, cancel := c.requestContext(ctx)
	defer cancel()

	_, err := c.room.RemoveParticipant(reqCtx, &livekit.RoomParticipantIdentity{
		Room:     room,
		Identity: identity,
	})
	if isTwirpNotFound(err) {
		return nil
	}
	return err
}

func isTwirpNotFound(err error) bool {
	if err == nil {
		return false
	}
	var twirpErr twirp.Error
	return errors.As(err, &twirpErr) && twirpErr.Code() == twirp.NotFound
}

// LiveKitTokenIssuer mints minimal, short-lived RoomJoin tokens.
type LiveKitTokenIssuer struct {
	apiKey    string
	apiSecret string
	now       func() time.Time
}

func NewLiveKitTokenIssuer(apiKey, apiSecret string) *LiveKitTokenIssuer {
	return &LiveKitTokenIssuer{apiKey: apiKey, apiSecret: apiSecret, now: time.Now}
}

func (i *LiveKitTokenIssuer) IssueJoinToken(ctx context.Context, roomName, identity string, ttl time.Duration) (string, time.Time, error) {
	_ = ctx
	allow := true
	deny := false
	grant := &auth.VideoGrant{
		RoomJoin:             true,
		Room:                 roomName,
		CanPublish:           &allow,
		CanSubscribe:         &allow,
		CanPublishData:       &deny,
		CanUpdateOwnMetadata: &deny,
		CanSubscribeMetrics:  &deny,
	}
	expiresAt := i.now().Add(ttl)
	token, err := auth.NewAccessToken(i.apiKey, i.apiSecret).
		SetIdentity(identity).
		SetVideoGrant(grant).
		SetValidFor(ttl).
		ToJWT()
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expiresAt, nil
}
