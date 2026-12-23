package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	rtcdao "github.com/hellopoisonx/aim/app/rtc/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/rtc/rpc/model/orm"
)

type fakeStore struct {
	calls        map[int64]*orm.RtcCall
	participants map[int64]*orm.RtcParticipant
	events       map[string]bool

	activateErr error
	// txHook is invoked after fn succeeds/fails inside WithTx in tests that
	// need to simulate an update error.
	txHook func(err error) error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		calls:        map[int64]*orm.RtcCall{},
		participants: map[int64]*orm.RtcParticipant{},
		events:       map[string]bool{},
	}
}

func cloneTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}

func cloneCall(c orm.RtcCall) orm.RtcCall {
	c.StartedAt = cloneTime(c.StartedAt)
	c.EndedAt = cloneTime(c.EndedAt)
	return c
}

func cloneParticipant(p orm.RtcParticipant) orm.RtcParticipant {
	p.JoinedAt = cloneTime(p.JoinedAt)
	p.LeftAt = cloneTime(p.LeftAt)
	p.LastEventAt = cloneTime(p.LastEventAt)
	return p
}

func (f *fakeStore) snapshot() (map[int64]orm.RtcCall, map[int64]orm.RtcParticipant, map[string]bool) {
	calls := make(map[int64]orm.RtcCall, len(f.calls))
	for id, c := range f.calls {
		calls[id] = cloneCall(*c)
	}
	parts := make(map[int64]orm.RtcParticipant, len(f.participants))
	for id, p := range f.participants {
		parts[id] = cloneParticipant(*p)
	}
	events := make(map[string]bool, len(f.events))
	for id, v := range f.events {
		events[id] = v
	}
	return calls, parts, events
}

func (f *fakeStore) restore(calls map[int64]orm.RtcCall, parts map[int64]orm.RtcParticipant, events map[string]bool) {
	f.calls = map[int64]*orm.RtcCall{}
	for id, c := range calls {
		v := c
		f.calls[id] = &v
	}
	f.participants = map[int64]*orm.RtcParticipant{}
	for id, p := range parts {
		v := p
		f.participants[id] = &v
	}
	f.events = events
}

func (f *fakeStore) CreateCall(_ context.Context, call orm.RtcCall) (orm.RtcCall, error) {
	for _, existing := range f.calls {
		if existing.ConversationID == call.ConversationID &&
			(existing.Status == orm.CallStatusStarting || existing.Status == orm.CallStatusActive) {
			return orm.RtcCall{}, rtcdao.ErrDuplicateKey
		}
	}
	if _, ok := f.calls[call.ID]; ok {
		return orm.RtcCall{}, rtcdao.ErrDuplicateKey
	}
	v := cloneCall(call)
	f.calls[call.ID] = &v
	return cloneCall(v), nil
}

func (f *fakeStore) GetCallByID(_ context.Context, id int64) (orm.RtcCall, error) {
	c, ok := f.calls[id]
	if !ok {
		return orm.RtcCall{}, rtcdao.ErrNotFound
	}
	return cloneCall(*c), nil
}
func (f *fakeStore) GetCallByRoomName(_ context.Context, roomName string) (orm.RtcCall, error) {
	for _, c := range f.calls {
		if c.RoomName == roomName {
			return cloneCall(*c), nil
		}
	}
	return orm.RtcCall{}, rtcdao.ErrNotFound
}

func (f *fakeStore) GetLiveCallByConversation(_ context.Context, conversationID int64) (orm.RtcCall, error) {
	var found *orm.RtcCall
	for _, c := range f.calls {
		if c.ConversationID == conversationID && (c.Status == orm.CallStatusStarting || c.Status == orm.CallStatusActive) {
			if found == nil || c.CreatedAt.After(found.CreatedAt) {
				found = c
			}
		}
	}
	if found == nil {
		return orm.RtcCall{}, rtcdao.ErrNotFound
	}
	return cloneCall(*found), nil
}

func (f *fakeStore) ListLiveCalls(_ context.Context) ([]orm.RtcCall, error) {
	var out []orm.RtcCall
	for _, c := range f.calls {
		if c.Status == orm.CallStatusStarting || c.Status == orm.CallStatusActive {
			out = append(out, cloneCall(*c))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeStore) ActivateCall(_ context.Context, id int64, startedAt time.Time, roomSID string) (orm.RtcCall, error) {
	if f.activateErr != nil {
		return orm.RtcCall{}, f.activateErr
	}
	c, ok := f.calls[id]
	if !ok {
		return orm.RtcCall{}, rtcdao.ErrNotFound
	}
	if c.Status != orm.CallStatusStarting {
		return cloneCall(*c), rtcdao.ErrConflict
	}
	c.Status = orm.CallStatusActive
	if c.StartedAt == nil {
		t := startedAt
		c.StartedAt = &t
	}
	if c.LiveKitRoomSID == "" {
		c.LiveKitRoomSID = roomSID
	}
	return cloneCall(*c), nil
}

func (f *fakeStore) FailCall(_ context.Context, id int64, endedAt time.Time, reason string) (orm.RtcCall, error) {
	c, ok := f.calls[id]
	if !ok {
		return orm.RtcCall{}, rtcdao.ErrNotFound
	}
	if c.Status == orm.CallStatusFailed {
		return cloneCall(*c), nil
	}
	if c.Status != orm.CallStatusStarting {
		return cloneCall(*c), rtcdao.ErrConflict
	}
	c.Status = orm.CallStatusFailed
	t := endedAt
	c.EndedAt = &t
	c.EndedReason = reason
	return cloneCall(*c), nil
}

func (f *fakeStore) FailStaleStartingCalls(_ context.Context, cutoff, endedAt time.Time, reason string) (int64, error) {
	var n int64
	for _, c := range f.calls {
		if c.Status == orm.CallStatusStarting && c.CreatedAt.Before(cutoff) {
			c.Status = orm.CallStatusFailed
			t := endedAt
			c.EndedAt = &t
			c.EndedReason = reason
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) RecordRoomStarted(_ context.Context, id int64, roomSID string, startedAt time.Time) (orm.RtcCall, error) {
	c, ok := f.calls[id]
	if !ok {
		return orm.RtcCall{}, rtcdao.ErrNotFound
	}
	if c.Status == orm.CallStatusStarting || c.Status == orm.CallStatusActive {
		if c.StartedAt == nil {
			t := startedAt
			c.StartedAt = &t
		}
		if c.LiveKitRoomSID == "" {
			c.LiveKitRoomSID = roomSID
		}
	}
	return cloneCall(*c), nil
}

func (f *fakeStore) FinishCall(_ context.Context, id int64, endedAt time.Time, reason string) (orm.RtcCall, error) {
	c, ok := f.calls[id]
	if !ok {
		return orm.RtcCall{}, rtcdao.ErrNotFound
	}
	if c.Status == orm.CallStatusEnded {
		if c.EndedReason == orm.EndReasonLiveKitAPIDelete && reason == orm.EndReasonCreatorEnded {
			c.EndedReason = reason
		}
		return cloneCall(*c), nil
	}
	if c.Status != orm.CallStatusStarting && c.Status != orm.CallStatusActive {
		return cloneCall(*c), rtcdao.ErrConflict
	}
	c.Status = orm.CallStatusEnded
	t := endedAt
	c.EndedAt = &t
	c.EndedReason = reason
	for _, p := range f.participants {
		if p.CallID == id && p.Status != orm.ParticipantStatusLeft {
			p.Status = orm.ParticipantStatusLeft
			if p.LeftAt == nil {
				lt := endedAt
				p.LeftAt = &lt
			}
		}
	}
	return cloneCall(*c), nil
}

func (f *fakeStore) CreateParticipant(_ context.Context, p orm.RtcParticipant) (orm.RtcParticipant, error) {
	if _, ok := f.participants[p.ID]; ok {
		return orm.RtcParticipant{}, rtcdao.ErrDuplicateKey
	}
	for _, existing := range f.participants {
		if existing.Identity == p.Identity {
			return orm.RtcParticipant{}, rtcdao.ErrDuplicateKey
		}
	}
	v := cloneParticipant(p)
	f.participants[p.ID] = &v
	return cloneParticipant(v), nil
}

func (f *fakeStore) GetParticipantByID(_ context.Context, id int64) (orm.RtcParticipant, error) {
	p, ok := f.participants[id]
	if !ok {
		return orm.RtcParticipant{}, rtcdao.ErrNotFound
	}
	return cloneParticipant(*p), nil
}

func (f *fakeStore) GetParticipantByIdentity(_ context.Context, identity string) (orm.RtcParticipant, error) {
	for _, p := range f.participants {
		if p.Identity == identity {
			return cloneParticipant(*p), nil
		}
	}
	return orm.RtcParticipant{}, rtcdao.ErrNotFound
}

func (f *fakeStore) ListJoinedParticipants(_ context.Context, callID int64) ([]orm.RtcParticipant, error) {
	return f.listParticipants(callID, func(status string) bool { return status == orm.ParticipantStatusJoined }), nil
}

func (f *fakeStore) ListLiveParticipants(_ context.Context, callID int64) ([]orm.RtcParticipant, error) {
	return f.listParticipants(callID, func(status string) bool { return status != orm.ParticipantStatusLeft }), nil
}

func (f *fakeStore) listParticipants(callID int64, keep func(string) bool) []orm.RtcParticipant {
	var out []orm.RtcParticipant
	for _, p := range f.participants {
		if p.CallID == callID && keep(p.Status) {
			out = append(out, cloneParticipant(*p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (f *fakeStore) MarkParticipantLeftByID(_ context.Context, id int64, leftAt time.Time) (int64, error) {
	p, ok := f.participants[id]
	if !ok {
		return 0, nil
	}
	if p.Status == orm.ParticipantStatusLeft {
		return 0, nil
	}
	p.Status = orm.ParticipantStatusLeft
	if p.LeftAt == nil {
		t := leftAt
		p.LeftAt = &t
	}
	return 1, nil
}

func (f *fakeStore) MarkParticipantJoinedByWebhook(_ context.Context, identity string, eventAt, joinedAt time.Time) (int64, error) {
	for _, p := range f.participants {
		if p.Identity != identity {
			continue
		}
		if p.Status != orm.ParticipantStatusJoining && p.Status != orm.ParticipantStatusJoined {
			return 0, nil
		}
		if p.LastEventAt != nil && eventAt.Before(*p.LastEventAt) {
			return 0, nil
		}
		p.Status = orm.ParticipantStatusJoined
		if p.JoinedAt == nil {
			t := joinedAt
			p.JoinedAt = &t
		}
		t := eventAt
		p.LastEventAt = &t
		return 1, nil
	}
	return 0, nil
}

func (f *fakeStore) MarkParticipantLeftByWebhook(_ context.Context, identity string, eventAt, leftAt time.Time) (int64, error) {
	for _, p := range f.participants {
		if p.Identity != identity {
			continue
		}
		if p.Status != orm.ParticipantStatusJoining && p.Status != orm.ParticipantStatusJoined {
			return 0, nil
		}
		if p.LastEventAt != nil && eventAt.Before(*p.LastEventAt) {
			return 0, nil
		}
		p.Status = orm.ParticipantStatusLeft
		if p.LeftAt == nil {
			t := leftAt
			p.LeftAt = &t
		}
		t := eventAt
		p.LastEventAt = &t
		return 1, nil
	}
	return 0, nil
}

func (f *fakeStore) MarkAllParticipantsLeft(_ context.Context, callID int64, leftAt time.Time) error {
	for _, p := range f.participants {
		if p.CallID == callID && p.Status != orm.ParticipantStatusLeft {
			p.Status = orm.ParticipantStatusLeft
			if p.LeftAt == nil {
				t := leftAt
				p.LeftAt = &t
			}
		}
	}
	return nil
}

func (f *fakeStore) FailStaleJoiningParticipants(_ context.Context, cutoff, leftAt time.Time) (int64, error) {
	var n int64
	for _, p := range f.participants {
		if p.Status == orm.ParticipantStatusJoining && p.CreatedAt.Before(cutoff) {
			p.Status = orm.ParticipantStatusLeft
			if p.LeftAt == nil {
				t := leftAt
				p.LeftAt = &t
			}
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) RecordWebhookEvent(_ context.Context, event orm.RtcWebhookEvent) (bool, error) {
	if f.events[event.EventID] {
		return false, nil
	}
	f.events[event.EventID] = true
	return true, nil
}

func (f *fakeStore) WithTx(ctx context.Context, fn func(tx Store) error) error {
	calls, parts, events := f.snapshot()
	err := fn(f)
	if f.txHook != nil {
		err = f.txHook(err)
	}
	if err != nil {
		f.restore(calls, parts, events)
	}
	return err
}

type fakeRoomClient struct {
	rooms        map[string]RoomInfo
	participants map[string]map[string]RemoteParticipant
	nextSID      int

	createErr     error
	deleteErr     error
	listRoomsErr  error
	listPartsErr  error
	removePartErr error
	createSpecs   []RoomSpec
	deleteCalls   []string
	removeCalls   []string
}

func newFakeRoomClient() *fakeRoomClient {
	return &fakeRoomClient{
		rooms:        map[string]RoomInfo{},
		participants: map[string]map[string]RemoteParticipant{},
		nextSID:      1,
	}
}

func (r *fakeRoomClient) CreateRoom(_ context.Context, spec RoomSpec) (RoomInfo, error) {
	if r.createErr != nil {
		return RoomInfo{}, r.createErr
	}
	r.createSpecs = append(r.createSpecs, spec)
	if info, ok := r.rooms[spec.Name]; ok {
		return info, nil
	}
	info := RoomInfo{Name: spec.Name, SID: fmt.Sprintf("RM_%d", r.nextSID)}
	r.nextSID++
	r.rooms[spec.Name] = info
	if r.participants[spec.Name] == nil {
		r.participants[spec.Name] = map[string]RemoteParticipant{}
	}
	return info, nil
}

func (r *fakeRoomClient) DeleteRoom(_ context.Context, room string) error {
	r.deleteCalls = append(r.deleteCalls, room)
	if r.deleteErr != nil {
		return r.deleteErr
	}
	delete(r.rooms, room)
	delete(r.participants, room)
	return nil
}

func (r *fakeRoomClient) ListRooms(_ context.Context, names []string) ([]RoomInfo, error) {
	if r.listRoomsErr != nil {
		return nil, r.listRoomsErr
	}
	wanted := map[string]bool{}
	for _, n := range names {
		wanted[n] = true
	}
	var out []RoomInfo
	for name, room := range r.rooms {
		if len(wanted) == 0 || wanted[name] {
			out = append(out, room)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (r *fakeRoomClient) ListParticipants(_ context.Context, room string) ([]RemoteParticipant, error) {
	if r.listPartsErr != nil {
		return nil, r.listPartsErr
	}
	parts, ok := r.participants[room]
	if !ok {
		return nil, errors.New("room not found")
	}
	var out []RemoteParticipant
	for _, p := range parts {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Identity < out[j].Identity })
	return out, nil
}

func (r *fakeRoomClient) RemoveParticipant(_ context.Context, room, identity string) error {
	r.removeCalls = append(r.removeCalls, room+":"+identity)
	if r.removePartErr != nil {
		return r.removePartErr
	}
	if parts, ok := r.participants[room]; ok {
		delete(parts, identity)
	}
	return nil
}

func (r *fakeRoomClient) addRemoteParticipant(room, identity string, joinedAt time.Time) {
	if r.participants[room] == nil {
		r.participants[room] = map[string]RemoteParticipant{}
	}
	r.participants[room][identity] = RemoteParticipant{Identity: identity, JoinedAt: joinedAt}
}

type fakeIDGenerator struct {
	next int64
}

func (g *fakeIDGenerator) NextID() (int64, error) {
	if g.next == 0 {
		g.next = 1000
	}
	id := g.next
	g.next++
	return id, nil
}

type fakeTokenIssuer struct {
	err       error
	expiresAt time.Time
	calls     []string
	ttl       time.Duration
}

func (t *fakeTokenIssuer) IssueJoinToken(_ context.Context, roomName, identity string, ttl time.Duration) (string, time.Time, error) {
	if t.err != nil {
		return "", time.Time{}, t.err
	}
	t.calls = append(t.calls, roomName+":"+identity)
	t.ttl = ttl
	expires := t.expiresAt
	if expires.IsZero() {
		expires = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return "token-" + identity, expires, nil
}

type fakeDirectory struct {
	members map[int64][]int64
}

func (d fakeDirectory) MemberIDs(_ context.Context, conversationID int64) ([]int64, error) {
	return d.members[conversationID], nil
}
