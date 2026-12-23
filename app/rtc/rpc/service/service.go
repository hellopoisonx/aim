// Package service implements the LiveKit RTC control plane: call lifecycle,
// participant authorization, token issuance and webhook reconciliation.
package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/zeromicro/go-zero/core/logc"

	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

// Store is the DAO surface used by the RTC service. WithTx passes a Store
// scoped to one database transaction.
type Store interface {
	CreateCall(ctx context.Context, call orm.RtcCall) (orm.RtcCall, error)
	GetCallByID(ctx context.Context, id int64) (orm.RtcCall, error)
	GetCallByRoomName(ctx context.Context, roomName string) (orm.RtcCall, error)
	GetLiveCallByConversation(ctx context.Context, conversationID int64) (orm.RtcCall, error)
	ListLiveCalls(ctx context.Context) ([]orm.RtcCall, error)
	ActivateCall(ctx context.Context, id int64, startedAt time.Time, roomSID string) (orm.RtcCall, error)
	FailCall(ctx context.Context, id int64, endedAt time.Time, reason string) (orm.RtcCall, error)
	FailStaleStartingCalls(ctx context.Context, cutoff, endedAt time.Time, reason string) (int64, error)
	RecordRoomStarted(ctx context.Context, id int64, roomSID string, startedAt time.Time) (orm.RtcCall, error)
	FinishCall(ctx context.Context, id int64, endedAt time.Time, reason string) (orm.RtcCall, error)

	CreateParticipant(ctx context.Context, participant orm.RtcParticipant) (orm.RtcParticipant, error)
	GetParticipantByID(ctx context.Context, id int64) (orm.RtcParticipant, error)
	GetParticipantByIdentity(ctx context.Context, identity string) (orm.RtcParticipant, error)
	ListJoinedParticipants(ctx context.Context, callID int64) ([]orm.RtcParticipant, error)
	ListLiveParticipants(ctx context.Context, callID int64) ([]orm.RtcParticipant, error)
	MarkParticipantLeftByID(ctx context.Context, id int64, leftAt time.Time) (int64, error)
	MarkParticipantJoinedByWebhook(ctx context.Context, identity string, eventAt, joinedAt time.Time) (int64, error)
	MarkParticipantLeftByWebhook(ctx context.Context, identity string, eventAt, leftAt time.Time) (int64, error)
	MarkAllParticipantsLeft(ctx context.Context, callID int64, leftAt time.Time) error
	FailStaleJoiningParticipants(ctx context.Context, cutoff, leftAt time.Time) (int64, error)

	RecordWebhookEvent(ctx context.Context, event orm.RtcWebhookEvent) (bool, error)
	WithTx(ctx context.Context, fn func(tx Store) error) error
}

// RoomSpec is the explicit LiveKit room creation request.
type RoomSpec struct {
	Name             string
	EmptyTimeout     uint32
	DepartureTimeout uint32
	MaxParticipants  uint32
}

// RoomInfo describes an open LiveKit room.
type RoomInfo struct {
	Name      string
	SID       string
	CreatedAt time.Time
}

// RemoteParticipant is one participant currently connected to a LiveKit room.
type RemoteParticipant struct {
	Identity string
	JoinedAt time.Time
}

// RoomClient abstracts the LiveKit RoomService calls used by the control plane.
type RoomClient interface {
	CreateRoom(ctx context.Context, spec RoomSpec) (RoomInfo, error)
	DeleteRoom(ctx context.Context, room string) error
	ListRooms(ctx context.Context, names []string) ([]RoomInfo, error)
	ListParticipants(ctx context.Context, room string) ([]RemoteParticipant, error)
	RemoveParticipant(ctx context.Context, room, identity string) error
}

// TokenIssuer mints short-lived LiveKit RoomJoin credentials.
type TokenIssuer interface {
	IssueJoinToken(ctx context.Context, roomName, identity string, ttl time.Duration) (token string, expiresAt time.Time, err error)
}

// ConversationDirectory resolves the authoritative AIM conversation membership.
type ConversationDirectory interface {
	MemberIDs(ctx context.Context, conversationID int64) ([]int64, error)
}

// IDGenerator allocates Snowflake IDs for calls and participants.
type IDGenerator interface {
	NextID() (int64, error)
}

// Config carries policy values from the rpc configuration.
type Config struct {
	PublicWSURL      string
	TokenTTL         time.Duration
	EmptyTimeout     uint32
	DepartureTimeout uint32
	MaxParticipants  uint32
	StartingTimeout  time.Duration
	JoiningTimeout   time.Duration
}

// Call is the service-level call view. Timestamps are Unix millis at the RPC boundary.
type Call struct {
	ID              int64
	ConversationID  int64
	RoomName        string
	CreatedBy       int64
	Status          string
	CreatedAt       time.Time
	StartedAt       *time.Time
	EndedAt         *time.Time
	EndedReason     string
	MaxParticipants int32
	Participants    []Participant
}

// Participant is the service-level participant view.
type Participant struct {
	ID       int64
	UserID   int64
	Status   string
	JoinedAt *time.Time
	LeftAt   *time.Time
}

// JoinAuthorization is returned from JoinCall.
type JoinAuthorization struct {
	CallID        int64
	ParticipantID int64
	LiveKitURL    string
	RoomName      string
	Token         string
	ExpiresAt     time.Time
}

// LeaveResult is returned from LeaveCall.
type LeaveResult struct {
	CallID        int64
	ParticipantID int64
	LeftAt        time.Time
}

// EndResult is returned from EndCall.
type EndResult struct {
	CallID      int64
	Status      string
	EndedAt     time.Time
	EndedReason string
}

// Service coordinates AIM RTC state with LiveKit.
type Service struct {
	store     Store
	rooms     RoomClient
	tokens    TokenIssuer
	directory ConversationDirectory
	ids       IDGenerator
	cfg       Config
	now       func() time.Time
	newID     func() string
	verifier  WebhookVerifier
}

type Option func(*Service)

// WithClock injects a deterministic clock for tests.
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// WithWebhookVerifier installs the LiveKit webhook signature verifier.
func WithWebhookVerifier(verifier WebhookVerifier) Option {
	return func(s *Service) {
		s.verifier = verifier
	}
}

// WithIdentityGenerator injects deterministic LiveKit participant identities in tests.
func WithIdentityGenerator(fn func() string) Option {
	return func(s *Service) {
		if fn != nil {
			s.newID = fn
		}
	}
}

func New(store Store, rooms RoomClient, tokens TokenIssuer, directory ConversationDirectory, ids IDGenerator, cfg Config, opts ...Option) *Service {
	cfg = normalizeConfig(cfg)
	s := &Service{
		store:     store,
		rooms:     rooms,
		tokens:    tokens,
		directory: directory,
		ids:       ids,
		cfg:       cfg,
		now:       time.Now,
		newID:     uuid.NewString,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func normalizeConfig(c Config) Config {
	if c.TokenTTL <= 0 {
		c.TokenTTL = 5 * time.Minute
	}
	if c.EmptyTimeout == 0 {
		c.EmptyTimeout = 300
	}
	if c.DepartureTimeout == 0 {
		c.DepartureTimeout = 20
	}
	if c.MaxParticipants == 0 {
		c.MaxParticipants = 50
	}
	if c.MaxParticipants > 1<<31-1 {
		c.MaxParticipants = 1<<31 - 1
	}
	if c.StartingTimeout <= 0 {
		c.StartingTimeout = 30 * time.Second
	}
	if c.JoiningTimeout <= 0 {
		c.JoiningTimeout = 2 * time.Minute
	}
	return c
}

func (s *Service) ensureMember(ctx context.Context, conversationID, userID int64) error {
	members, err := s.directory.MemberIDs(ctx, conversationID)
	if err != nil {
		return internalErr(ctx, "resolve conversation members", err)
	}
	if slices.Contains(members, userID) {
		return nil
	}
	return errorx.NewCodeError(errorx.CodeRTCNotMember, "not a conversation member")
}

func internalErr(ctx context.Context, operation string, err error) error {
	logc.Errorf(ctx, "rtc %s failed: %v", operation, err)
	return errorx.NewCodeError(errorx.CodeInternal, "internal error")
}

func (s *Service) nextID(ctx context.Context, operation string) (int64, error) {
	id, err := s.ids.NextID()
	if err != nil {
		return 0, internalErr(ctx, operation, err)
	}
	if id <= 0 {
		return 0, internalErr(ctx, operation, fmt.Errorf("non-positive generated id %d", id))
	}
	return id, nil
}

func toParticipant(p orm.RtcParticipant) Participant {
	return Participant{
		ID:       p.ID,
		UserID:   p.UserID,
		Status:   p.Status,
		JoinedAt: p.JoinedAt,
		LeftAt:   p.LeftAt,
	}
}

func toCall(call orm.RtcCall, participants []orm.RtcParticipant) Call {
	out := Call{
		ID:              call.ID,
		ConversationID:  call.ConversationID,
		RoomName:        call.RoomName,
		CreatedBy:       call.CreatedBy,
		Status:          call.Status,
		CreatedAt:       call.CreatedAt,
		StartedAt:       call.StartedAt,
		EndedAt:         call.EndedAt,
		EndedReason:     call.EndedReason,
		MaxParticipants: call.MaxParticipants,
		Participants:    make([]Participant, 0, len(participants)),
	}
	for _, p := range participants {
		out.Participants = append(out.Participants, toParticipant(p))
	}
	return out
}
