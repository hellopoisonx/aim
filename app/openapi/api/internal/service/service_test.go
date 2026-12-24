package service

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/config"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/identity"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

type seqID struct{ n int64 }

func (s *seqID) NextID() (int64, error) { s.n++; return s.n, nil }

type fakeVersions struct{ version int64 }

func (f *fakeVersions) Set(_ context.Context, _ int64, v int64) error { f.version = v; return nil }

type fakeStore struct {
	*dao.Store
	mu            sync.Mutex
	apps          map[int64]orm.OpenAPIApp
	policies      map[int64][]orm.OpenAPIPolicy
	creds         map[int64]orm.OpenAPICredential
	installs      map[int64]orm.OpenAPIInstallation
	nextInstallID int64
	failSetActive bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{apps: map[int64]orm.OpenAPIApp{}, policies: map[int64][]orm.OpenAPIPolicy{}, creds: map[int64]orm.OpenAPICredential{}, installs: map[int64]orm.OpenAPIInstallation{}}
}
func (f *fakeStore) CreateApp(_ context.Context, app orm.OpenAPIApp) (orm.OpenAPIApp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apps[app.AppID] = app
	return app, nil
}
func (f *fakeStore) GetApp(_ context.Context, id int64) (orm.OpenAPIApp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.apps[id]
	if !ok || a.DeletedAt != nil {
		return orm.OpenAPIApp{}, dao.ErrNotFound
	}
	return a, nil
}
func (f *fakeStore) ListAppsByOwner(_ context.Context, owner int64) ([]orm.OpenAPIApp, error) {
	var out []orm.OpenAPIApp
	for _, a := range f.apps {
		if a.OwnerUserID == owner && a.DeletedAt == nil {
			out = append(out, a)
		}
	}
	return out, nil
}
func (f *fakeStore) UpdateApp(_ context.Context, id int64, fields map[string]any) (orm.OpenAPIApp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.apps[id]
	if !ok {
		return orm.OpenAPIApp{}, dao.ErrNotFound
	}
	if v, ok := fields["name"].(string); ok {
		a.Name = v
	}
	if v, ok := fields["nickname"].(string); ok {
		a.Nickname = v
	}
	if v, ok := fields["avatar"].(string); ok {
		a.Avatar = v
	}
	if v, ok := fields["description"].(string); ok {
		a.Description = v
	}
	a.UpdatedAt = time.Now()
	f.apps[id] = a
	return a, nil
}
func (f *fakeStore) SetAppStatus(_ context.Context, id int64, status string) (orm.OpenAPIApp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failSetActive && status == orm.AppStatusActive {
		f.failSetActive = false
		return orm.OpenAPIApp{}, errors.New("db down")
	}
	a := f.apps[id]
	a.Status = status
	a.UpdatedAt = time.Now()
	f.apps[id] = a
	return a, nil
}
func (f *fakeStore) SoftDeleteApp(_ context.Context, id int64, status string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.apps[id]
	a.Status = status
	now := time.Now()
	a.DeletedAt = &now
	f.apps[id] = a
	return 1, nil
}
func (f *fakeStore) ListAppsByStatus(_ context.Context, statuses []string) ([]orm.OpenAPIApp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	set := map[string]bool{}
	for _, s := range statuses {
		set[s] = true
	}
	var out []orm.OpenAPIApp
	for _, a := range f.apps {
		if set[a.Status] && a.DeletedAt == nil {
			out = append(out, a)
		}
	}
	return out, nil
}
func (f *fakeStore) ReplacePolicies(_ context.Context, appID, _ int64, rules []orm.OpenAPIPolicy) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.policies[appID] = append([]orm.OpenAPIPolicy(nil), rules...)
	a := f.apps[appID]
	a.PolicyVersion++
	f.apps[appID] = a
	return a.PolicyVersion, nil
}
func (f *fakeStore) ListPolicies(_ context.Context, appID int64) ([]orm.OpenAPIPolicy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]orm.OpenAPIPolicy(nil), f.policies[appID]...), nil
}
func (f *fakeStore) CreateCredential(_ context.Context, row orm.OpenAPICredential) (orm.OpenAPICredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creds[row.CredentialID] = row
	return row, nil
}
func (f *fakeStore) GetCredential(_ context.Context, appID, id int64) (orm.OpenAPICredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.creds[id]
	if !ok || c.AppID != appID {
		return orm.OpenAPICredential{}, dao.ErrNotFound
	}
	return c, nil
}
func (f *fakeStore) ListCredentials(_ context.Context, appID int64) ([]orm.OpenAPICredential, error) {
	var out []orm.OpenAPICredential
	for _, c := range f.creds {
		if c.AppID == appID {
			out = append(out, c)
		}
	}
	return out, nil
}
func (f *fakeStore) RevokeCredential(_ context.Context, appID, id int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.creds[id]
	if !ok || c.AppID != appID || c.RevokedAt != nil {
		return 0, nil
	}
	now := time.Now()
	c.RevokedAt = &now
	f.creds[id] = c
	return 1, nil
}
func (f *fakeStore) RevokeAllCredentials(_ context.Context, appID int64) (int64, error) {
	var n int64
	for id, c := range f.creds {
		if c.AppID == appID && c.RevokedAt == nil {
			now := time.Now()
			c.RevokedAt = &now
			f.creds[id] = c
			n++
		}
	}
	return n, nil
}
func (f *fakeStore) RotateCredential(_ context.Context, oldID int64, repl orm.OpenAPICredential) (orm.OpenAPICredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.creds[oldID]
	if !ok || old.RevokedAt != nil {
		return orm.OpenAPICredential{}, dao.ErrConflict
	}
	now := time.Now()
	old.RevokedAt = &now
	f.creds[oldID] = old
	f.creds[repl.CredentialID] = repl
	return repl, nil
}
func (f *fakeStore) CreateInstallation(_ context.Context, row orm.OpenAPIInstallation) (orm.OpenAPIInstallation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextInstallID++
	row.ID = f.nextInstallID
	f.installs[row.ID] = row
	return row, nil
}
func (f *fakeStore) GetLiveInstallation(_ context.Context, appID, convID int64) (orm.OpenAPIInstallation, error) {
	for _, i := range f.installs {
		if i.AppID == appID && i.ConversationID == convID && i.Status != orm.InstallationRevoked && i.Status != orm.InstallationError {
			return i, nil
		}
	}
	return orm.OpenAPIInstallation{}, dao.ErrNotFound
}
func (f *fakeStore) GetActiveInstallation(_ context.Context, appID, convID int64) (orm.OpenAPIInstallation, error) {
	for _, i := range f.installs {
		if i.AppID == appID && i.ConversationID == convID && i.Status == orm.InstallationActive {
			return i, nil
		}
	}
	return orm.OpenAPIInstallation{}, dao.ErrNotFound
}
func (f *fakeStore) UpdateInstallationStatus(_ context.Context, id int64, status, lastErr string, revoked *time.Time) (orm.OpenAPIInstallation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.installs[id]
	i.Status = status
	i.LastError = lastErr
	i.RevokedAt = revoked
	f.installs[id] = i
	return i, nil
}
func (f *fakeStore) ActivateInstallation(_ context.Context, id int64, at time.Time) (orm.OpenAPIInstallation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.installs[id]
	i.Status = orm.InstallationActive
	i.InstalledAt = at
	i.LastError = ""
	f.installs[id] = i
	return i, nil
}
func (f *fakeStore) MarkInstallationRevoked(_ context.Context, id int64, status, lastErr string) (orm.OpenAPIInstallation, error) {
	now := time.Now()
	return f.UpdateInstallationStatus(context.Background(), id, status, lastErr, &now)
}
func (f *fakeStore) ListLiveInstallations(_ context.Context, appID int64) ([]orm.OpenAPIInstallation, error) {
	var out []orm.OpenAPIInstallation
	for _, i := range f.installs {
		if i.AppID == appID && i.Status != orm.InstallationRevoked {
			out = append(out, i)
		}
	}
	return out, nil
}
func (f *fakeStore) ListAllInstallations(_ context.Context, appID int64) ([]orm.OpenAPIInstallation, error) {
	var out []orm.OpenAPIInstallation
	for _, i := range f.installs {
		if i.AppID == appID {
			out = append(out, i)
		}
	}
	return out, nil
}
func (f *fakeStore) ListInstallationsByStatus(_ context.Context, statuses []string) ([]orm.OpenAPIInstallation, error) {
	set := map[string]bool{}
	for _, s := range statuses {
		set[s] = true
	}
	var out []orm.OpenAPIInstallation
	for _, i := range f.installs {
		if set[i.Status] {
			out = append(out, i)
		}
	}
	return out, nil
}

type fakeBridge struct {
	logicpb.OpenAPIBridgeServiceClient
	ensureCalls    int
	statusCalls    []int32
	installErr     error
	memberErr      error
	convID         int64
	uninstallCalls int
	runtimeState   runtimeBridgeState
}

func (f *fakeBridge) EnsureShadowIdentity(context.Context, *logicpb.EnsureShadowIdentityReq, ...grpc.CallOption) (*logicpb.ShadowIdentityResp, error) {
	f.ensureCalls++
	return &logicpb.ShadowIdentityResp{ShadowUserId: 1}, nil
}
func (f *fakeBridge) SyncShadowProfile(context.Context, *logicpb.SyncShadowProfileReq, ...grpc.CallOption) (*logicpb.ShadowIdentityResp, error) {
	return &logicpb.ShadowIdentityResp{}, nil
}
func (f *fakeBridge) SetShadowStatus(_ context.Context, req *logicpb.SetShadowStatusReq, _ ...grpc.CallOption) (*logicpb.ShadowIdentityResp, error) {
	f.statusCalls = append(f.statusCalls, req.GetStatus())
	return &logicpb.ShadowIdentityResp{}, nil
}
func (f *fakeBridge) InstallShadowMember(context.Context, *logicpb.InstallShadowMemberReq, ...grpc.CallOption) (*logicpb.InstallShadowMemberResp, error) {
	if f.installErr != nil {
		return nil, f.installErr
	}
	return &logicpb.InstallShadowMemberResp{}, nil
}
func (f *fakeBridge) UninstallShadowMember(context.Context, *logicpb.UninstallShadowMemberReq, ...grpc.CallOption) (*logicpb.UninstallShadowMemberResp, error) {
	f.uninstallCalls++
	return &logicpb.UninstallShadowMemberResp{}, nil
}
func (f *fakeBridge) CreateExternalDirectConversation(context.Context, *logicpb.CreateExternalDirectConversationReq, ...grpc.CallOption) (*logicpb.CreateExternalDirectConversationResp, error) {
	id := f.convID
	if id == 0 {
		id = 777
	}
	return &logicpb.CreateExternalDirectConversationResp{Conversation: &logicpb.ConversationResponse{Id: id, ConversationType: "direct", Name: "svc"}}, nil
}

func fmtInt(v int64) string { return strconv.FormatInt(v, 10) }
func mustID(t *testing.T, raw string) int64 {
	t.Helper()
	v, err := strconv.ParseInt(raw, 10, 64)
	require.NoError(t, err)
	return v
}

func structConfig() config.Config { return config.Config{} }

func newTestService(st *fakeStore, br *fakeBridge) *Service {
	return New(st, &seqID{}, br, nil, authz.NewEngine(st, nil), &fakeVersions{}, structConfig())
}

func serviceKinds(t *testing.T, svc *Service) {
	t.Helper()
	ctx := context.Background()
	for _, kind := range []string{orm.KindService, orm.KindBot} {
		resp, err := svc.CreateApp(ctx, 1, &types.CreateAppRequest{Kind: kind, Name: "app-" + kind})
		require.NoError(t, err)
		require.Equal(t, orm.AppStatusActive, resp.App.Status)
		require.Equal(t, kind, resp.App.Kind)
	}
}

func TestCreateAppKindsAndCredentialLifecycle(t *testing.T) {
	st := newFakeStore()
	br := &fakeBridge{}
	svc := newTestService(st, br)
	ctx := context.Background()
	serviceKinds(t, svc)
	require.Equal(t, 2, br.ensureCalls)

	var appID int64
	for id := range st.apps {
		appID = id
		break
	}
	cred, err := svc.CreateCredential(ctx, 1, &types.CreateCredentialRequest{Id: fmtInt(appID), Name: "prod"})
	require.NoError(t, err)
	require.Contains(t, cred.PlaintextSecret, "aim_oa_")
	require.Equal(t, "active", cred.Credential.Status)
	oldID := cred.Credential.CredentialId

	rot, err := svc.RotateCredential(ctx, 1, &types.CredentialActionRequest{Id: fmtInt(appID), CredentialId: oldID})
	require.NoError(t, err)
	require.NotEqual(t, oldID, rot.Credential.CredentialId)
	oldRow, _ := st.GetCredential(ctx, appID, mustID(t, oldID))
	require.NotNil(t, oldRow.RevokedAt, "old credential must be revoked on rotation")

	rev, err := svc.RevokeCredential(ctx, 1, &types.CredentialActionRequest{Id: fmtInt(appID), CredentialId: rot.Credential.CredentialId})
	require.NoError(t, err)
	require.True(t, rev.Revoked)

	_, err = svc.CreateCredential(ctx, 2, &types.CreateCredentialRequest{Id: fmtInt(appID), Name: "other-owner"})
	require.Error(t, err)
}

func TestCreateAppCrashAfterBridgeRecoversViaReconcile(t *testing.T) {
	st := newFakeStore()
	br := &fakeBridge{}
	svc := newTestService(st, br)
	ctx := context.Background()
	st.failSetActive = true
	_, err := svc.CreateApp(ctx, 1, &types.CreateAppRequest{Kind: orm.KindService, Name: "recover"})
	require.Error(t, err)
	require.Equal(t, orm.AppStatusProvisioning, st.apps[1].Status)
	require.Equal(t, 1, br.ensureCalls)

	require.NoError(t, svc.ReconcileOnce(ctx))
	require.Equal(t, orm.AppStatusActive, st.apps[1].Status)
	require.Equal(t, 2, br.ensureCalls)
	require.NotEmpty(t, st.policies[1])
}

func TestInstallUninstallAndDriftNeverReaddsMember(t *testing.T) {
	st := newFakeStore()
	br := &fakeBridge{}
	svc := newTestService(st, br)
	ctx := context.Background()
	created, err := svc.CreateApp(ctx, 1, &types.CreateAppRequest{Kind: orm.KindBot, Name: "install"})
	require.NoError(t, err)
	inst, err := svc.InstallApp(ctx, 1, &types.InstallAppRequest{Id: created.App.AppId, ConversationId: "88"})
	require.NoError(t, err)
	require.Equal(t, orm.InstallationActive, inst.Installation.Status)

	// Simulate main IM admin removing the shadow: reconcile marks error and
	// never calls InstallShadowMember again for the active installation.
	br.installErr = errors.New("should not reinstall")
	br.memberErr = errorx.NewCodeError(errorx.CodeConversationNotMember, "not member")
	require.NoError(t, svc.ReconcileOnce(ctx))
	for _, row := range st.installs {
		require.Equal(t, orm.InstallationError, row.Status)
	}

	// Disable revokes credentials and removes installations.
	st2 := newFakeStore()
	br2 := &fakeBridge{}
	svc2 := newTestService(st2, br2)
	created2, _ := svc2.CreateApp(ctx, 1, &types.CreateAppRequest{Kind: orm.KindService, Name: "disable"})
	_, _ = svc2.InstallApp(ctx, 1, &types.InstallAppRequest{Id: created2.App.AppId, ConversationId: "99"})
	appID := mustID(t, created2.App.AppId)
	_, err = svc2.CreateCredential(ctx, 1, &types.CreateCredentialRequest{Id: created2.App.AppId, Name: "c"})
	require.NoError(t, err)
	_, err = svc2.SetAppEnabled(ctx, 1, created2.App.AppId, false)
	require.NoError(t, err)
	require.Equal(t, orm.AppStatusDisabled, st2.apps[appID].Status)
	require.Equal(t, int32(0), br2.statusCalls[len(br2.statusCalls)-1])
	for _, c := range st2.creds {
		require.NotNil(t, c.RevokedAt)
	}
	require.Equal(t, 1, br2.uninstallCalls)
}

type runtimeBridgeState struct {
	conversations []*logicpb.ConversationResponse
	history       *logicpb.GetConversationHistoryResp
	messages      *logicpb.GetExternalConversationMessagesResp
	messagesReq   *logicpb.GetExternalConversationMessagesReq
	members       *logicpb.GetConversationMembersDetailResp
	reads         *logicpb.ListConversationReadStatesResp
	ingested      *logicpb.IngestExternalMessageResp
	ingestCalls   int
	historyErr    error
	messagesErr   error
	membersErr    error
}

func (f *fakeBridge) ListExternalConversations(context.Context, *logicpb.ListExternalConversationsReq, ...grpc.CallOption) (*logicpb.ListExternalConversationsResp, error) {
	return &logicpb.ListExternalConversationsResp{Conversations: f.runtimeState.conversations}, nil
}
func (f *fakeBridge) GetExternalConversationHistory(context.Context, *logicpb.GetExternalConversationHistoryReq, ...grpc.CallOption) (*logicpb.GetConversationHistoryResp, error) {
	if f.runtimeState.historyErr != nil {
		return nil, f.runtimeState.historyErr
	}
	return f.runtimeState.history, nil
}
func (f *fakeBridge) GetExternalConversationMessages(_ context.Context, req *logicpb.GetExternalConversationMessagesReq, _ ...grpc.CallOption) (*logicpb.GetExternalConversationMessagesResp, error) {
	f.runtimeState.messagesReq = req
	if f.runtimeState.messagesErr != nil {
		return nil, f.runtimeState.messagesErr
	}
	return f.runtimeState.messages, nil
}
func (f *fakeBridge) GetExternalConversationMembers(context.Context, *logicpb.GetExternalConversationMembersReq, ...grpc.CallOption) (*logicpb.GetConversationMembersDetailResp, error) {
	if f.runtimeState.membersErr != nil {
		return nil, f.runtimeState.membersErr
	}
	if f.memberErr != nil {
		return nil, f.memberErr
	}
	return f.runtimeState.members, nil
}
func (f *fakeBridge) ListExternalReadStates(context.Context, *logicpb.ListExternalReadStatesReq, ...grpc.CallOption) (*logicpb.ListConversationReadStatesResp, error) {
	return f.runtimeState.reads, nil
}
func (f *fakeBridge) UpdateExternalReadReceipt(context.Context, *logicpb.UpdateExternalReadReceiptReq, ...grpc.CallOption) (*logicpb.UpdateReadReceiptResp, error) {
	return &logicpb.UpdateReadReceiptResp{ReadState: &logicpb.ReadStateItem{UserId: 3, LastReadMessageId: 4, UpdatedAt: 5}}, nil
}
func (f *fakeBridge) IngestExternalMessage(context.Context, *logicpb.IngestExternalMessageReq, ...grpc.CallOption) (*logicpb.IngestExternalMessageResp, error) {
	f.runtimeState.ingestCalls++
	if f.runtimeState.ingested != nil {
		return f.runtimeState.ingested, nil
	}
	return &logicpb.IngestExternalMessageResp{MessageId: 123, ClientMsgId: "c1", AcceptedAt: 456}, nil
}

func runtimeContext(app orm.OpenAPIApp, credID int64, scopes []string) context.Context {
	return identity.WithApp(context.Background(), identity.AppIdentity{
		AppID: app.AppID, ShadowUserID: app.ShadowUserID, Kind: app.Kind,
		CredentialID: credID, Scopes: scopes, Status: orm.AppStatusActive,
	})
}

func TestRuntimeListConversationsFiltersToActiveInstallations(t *testing.T) {
	st := newFakeStore()
	br := &fakeBridge{}
	svc := newTestService(st, br)
	ctx := context.Background()
	created, err := svc.CreateApp(ctx, 1, &types.CreateAppRequest{Kind: orm.KindService, Name: "runtime-list"})
	require.NoError(t, err)
	appID := mustID(t, created.App.AppId)
	_, err = svc.InstallApp(ctx, 1, &types.InstallAppRequest{Id: created.App.AppId, ConversationId: "101"})
	require.NoError(t, err)
	app := st.apps[appID]
	br.runtimeState.conversations = []*logicpb.ConversationResponse{
		{Id: 101, ConversationType: "direct", Name: "installed"},
		{Id: 102, ConversationType: "group", Name: "stale"},
	}
	resp, err := svc.ListConversations(runtimeContext(app, 9, defaultRuntimeScopes()))
	require.NoError(t, err)
	require.Len(t, resp.Conversations, 1)
	require.Equal(t, "101", resp.Conversations[0].ConversationId)
}

func TestRuntimeSendMessageAndHistoryMapping(t *testing.T) {
	st := newFakeStore()
	br := &fakeBridge{}
	svc := newTestService(st, br)
	ctx := context.Background()
	created, err := svc.CreateApp(ctx, 1, &types.CreateAppRequest{Kind: orm.KindBot, Name: "runtime-send"})
	require.NoError(t, err)
	appID := mustID(t, created.App.AppId)
	_, err = svc.InstallApp(ctx, 1, &types.InstallAppRequest{Id: created.App.AppId, ConversationId: "202"})
	require.NoError(t, err)
	app := st.apps[appID]
	rctx := runtimeContext(app, 9, defaultRuntimeScopes())

	sent, err := svc.SendMessage(rctx, &types.SendMessageRequest{
		ConversationId: "202", MessageType: "text", Content: "hello", ClientMsgId: "c1",
	})
	require.NoError(t, err)
	require.Equal(t, "123", sent.MessageId)
	require.Equal(t, 1, br.runtimeState.ingestCalls)

	br.runtimeState.history = &logicpb.GetConversationHistoryResp{
		Messages: []*logicpb.MessageItem{{
			Id: 1, ConversationId: 202, SenderId: 7, MessageType: "text", Content: "hi",
			ClientMsgId: "m1", CreatedAt: 10, SenderInfo: &logicpb.SenderInfo{Name: "sender"},
			ReadDetails: []*logicpb.MessageReadDetailItem{{UserId: 8, IsRead: true, LastReadMessageId: 1}},
		}},
		ReadStates: []*logicpb.ReadStateItem{{UserId: 8, LastReadMessageId: 1}},
		HasMore:    true, NextCursorCreatedAt: 10, NextCursorId: 1,
	}
	resp, err := svc.GetConversationHistory(rctx, &types.GetConversationHistoryRequest{Id: "202", Limit: 20})
	require.NoError(t, err)
	require.Len(t, resp.Messages, 1)
	require.Equal(t, "7", resp.Messages[0].SenderId)
	require.Equal(t, "1", resp.Messages[0].Id)
	require.Equal(t, "1", resp.NextCursorId)
	require.True(t, resp.HasMore)
	require.Len(t, resp.ReadStates, 1)
}

func TestRuntimeGetConversationMessagesMappingAndValidation(t *testing.T) {
	st := newFakeStore()
	br := &fakeBridge{}
	svc := newTestService(st, br)
	ctx := context.Background()
	created, err := svc.CreateApp(ctx, 1, &types.CreateAppRequest{Kind: orm.KindBot, Name: "runtime-messages"})
	require.NoError(t, err)
	_, err = svc.InstallApp(ctx, 1, &types.InstallAppRequest{Id: created.App.AppId, ConversationId: "404"})
	require.NoError(t, err)
	app := st.apps[mustID(t, created.App.AppId)]
	rctx := runtimeContext(app, 9, defaultRuntimeScopes())
	br.runtimeState.messages = &logicpb.GetExternalConversationMessagesResp{
		Messages: []*logicpb.MessageItem{{
			Id: 21, ConversationId: 404, SenderId: 7, MessageType: "text", Content: "newer",
			ClientMsgId: "m21", CreatedAt: 30, Seq: 3, SenderInfo: &logicpb.SenderInfo{Name: "sender"},
		}},
		NextCursorId: 21,
		HasMore:      true,
	}

	resp, err := svc.GetConversationMessages(rctx, &types.GetConversationMessagesRequest{
		Id: "404", CursorId: "20", Direction: "forward", Limit: 20,
	})
	require.NoError(t, err)
	require.Len(t, resp.Messages, 1)
	require.Equal(t, "21", resp.Messages[0].Id)
	require.Equal(t, "21", resp.NextCursorId)
	require.True(t, resp.HasMore)
	require.NotNil(t, br.runtimeState.messagesReq)
	require.Equal(t, app.ShadowUserID, br.runtimeState.messagesReq.ShadowUserId)
	require.Equal(t, int64(20), br.runtimeState.messagesReq.CursorId)
	require.Equal(t, "forward", br.runtimeState.messagesReq.Direction)

	_, err = svc.GetConversationMessages(rctx, &types.GetConversationMessagesRequest{Id: "404", Direction: "sideways"})
	require.Error(t, err)
	require.Equal(t, errorx.CodeBadInput, bizCodeOf(err).Code)
	_, err = svc.GetConversationMessages(rctx, &types.GetConversationMessagesRequest{Id: "404", CursorId: "not-an-id"})
	require.Error(t, err)
	require.Equal(t, errorx.CodeBadInput, bizCodeOf(err).Code)
}

func TestRuntimeMembershipDriftMarksInstallationError(t *testing.T) {
	st := newFakeStore()
	br := &fakeBridge{}
	svc := newTestService(st, br)
	ctx := context.Background()
	created, err := svc.CreateApp(ctx, 1, &types.CreateAppRequest{Kind: orm.KindService, Name: "runtime-drift"})
	require.NoError(t, err)
	appID := mustID(t, created.App.AppId)
	_, err = svc.InstallApp(ctx, 1, &types.InstallAppRequest{Id: created.App.AppId, ConversationId: "303"})
	require.NoError(t, err)
	app := st.apps[appID]
	br.memberErr = errorx.NewCodeError(errorx.CodeConversationNotMember, "not a member")
	_, err = svc.GetConversationMembers(runtimeContext(app, 9, defaultRuntimeScopes()), "303")
	require.Error(t, err)
	require.Equal(t, errorx.CodeForbidden, bizCodeOf(err).Code)
	for _, row := range st.installs {
		require.Equal(t, orm.InstallationError, row.Status)
	}
}
