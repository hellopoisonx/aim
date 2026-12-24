package authz

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	"github.com/stretchr/testify/require"
)

type fakeLoader struct {
	rules map[int64][]Rule
	err   error
	calls int
}

func (f *fakeLoader) ListPolicies(_ context.Context, appID int64) ([]orm.OpenAPIPolicy, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := make([]orm.OpenAPIPolicy, 0, len(f.rules[appID]))
	for i, r := range f.rules[appID] {
		conditions, _ := ConditionsToJSON(r.Conditions)
		out = append(out, orm.OpenAPIPolicy{
			ID: int64(i + 1), AppID: appID, Subject: r.Subject, Resource: r.Resource,
			Action: r.Action, Effect: r.Effect, Priority: r.Priority,
			Conditions: conditions, Enabled: true,
		})
	}
	return out, nil
}

type fakeVersions struct{ version int64 }

func (f *fakeVersions) Get(context.Context, int64) (int64, error) { return f.version, nil }

func toORMRules(appID, owner int64, kind string) []Rule {
	return DefaultPolicies(appID, owner, kind)
}

func runtimeReq(appID, owner, credential int64, kind string, scopes []string, action, resource string) Request {
	return Request{
		Subject: "credential:" + strconv.FormatInt(credential, 10), AppID: appID,
		OwnerUserID: owner, Kind: kind, CredentialID: credential, Scopes: scopes,
		Resource: resource, Action: action, InstallationStatus: orm.InstallationActive,
		CredentialStatus: "active",
	}
}

func TestDefaultPolicyOwnerAndRuntimeMatrix(t *testing.T) {
	loader := &fakeLoader{rules: map[int64][]Rule{
		10: DefaultPolicies(10, 1, orm.KindService),
		11: DefaultPolicies(11, 1, orm.KindBot),
		12: DefaultPolicies(12, 2, orm.KindService),
	}}
	engine := NewEngine(loader, nil)
	ctx := context.Background()
	owner := Request{Subject: "user:1", AppID: 10, OwnerUserID: 1, Kind: orm.KindService, Resource: ResourceApp, Action: ActionAppUpdate}
	ok, err := engine.Authorize(ctx, 10, 1, owner)
	require.NoError(t, err)
	require.True(t, ok)
	owner.Subject = "user:2"
	ok, err = engine.Authorize(ctx, 10, 1, owner)
	require.NoError(t, err)
	require.False(t, ok, "non-owner must not manage another app")

	scopes := []string{
		ActionConversationList, ActionConversationHistory, ActionMessageSend,
		ActionReceiptWrite, ActionAttachmentDownload, ActionWebhookManage, ActionWebhookSubscribe,
	}
	for _, kind := range []string{orm.KindService, orm.KindBot} {
		appID := int64(10)
		if kind == orm.KindBot {
			appID = 11
		}
		for _, action := range []string{
			ActionConversationHistory, ActionMessageSend, ActionReceiptWrite, ActionAttachmentDownload,
		} {
			ok, err = engine.Authorize(ctx, appID, 1, runtimeReq(appID, 1, 99, kind, scopes, action, ResourceConversation))
			require.NoError(t, err)
			require.True(t, ok, "kind %s action %s should be allowed", kind, action)
		}
	}

	// Credential without the scope is denied even when the installation is active.
	ok, err = engine.Authorize(ctx, 10, 1, runtimeReq(10, 1, 99, orm.KindService, []string{ActionConversationList}, ActionMessageSend, ResourceConversation))
	require.NoError(t, err)
	require.False(t, ok)

	// Inactive installation blocks conversation actions.
	req := runtimeReq(10, 1, 99, orm.KindService, scopes, ActionMessageSend, ResourceConversation)
	req.InstallationStatus = orm.InstallationPending
	ok, err = engine.Authorize(ctx, 10, 1, req)
	require.NoError(t, err)
	require.False(t, ok)

	// App 12 has owner 2; owner 1's rule from app 10 must not leak across apps.
	ok, err = engine.Authorize(ctx, 12, 1, Request{
		Subject: "user:1", AppID: 12, OwnerUserID: 2, Resource: ResourceApp, Action: ActionAppUpdate,
	})
	require.NoError(t, err)
	require.False(t, ok)
}

func TestExplicitDenyWinsOverOwnerAllow(t *testing.T) {
	rules := DefaultPolicies(1, 1, orm.KindService)
	deny := Rule{Subject: "user:1", Resource: ResourceApp, Action: ActionAppDelete, Effect: EffectDeny, Priority: 999}
	rules = append(rules, Rule{Subject: "user:1", Resource: ResourceAll, Action: ActionAppDelete, Effect: EffectAllow, Priority: 1000}, deny)
	req := Request{Subject: "user:1", AppID: 1, OwnerUserID: 1, Resource: ResourceApp, Action: ActionAppDelete}
	require.False(t, Evaluate(rules, req))
}

func TestCredentialCannotManageAppByDefault(t *testing.T) {
	rules := DefaultPolicies(1, 1, orm.KindBot)
	req := Request{
		Subject: "credential:5", AppID: 1, OwnerUserID: 1, CredentialID: 5,
		Scopes: []string{ActionCredentialManage}, Resource: ResourceCredential, Action: ActionCredentialManage,
	}
	require.False(t, Evaluate(rules, req))
}

func TestEngineCacheVersionAndFailClosed(t *testing.T) {
	loader := &fakeLoader{rules: map[int64][]Rule{10: DefaultPolicies(10, 1, orm.KindService)}}
	versions := &fakeVersions{version: 1}
	engine := NewEngine(loader, versions)
	req := Request{Subject: "user:1", AppID: 10, OwnerUserID: 1, Resource: ResourceApp, Action: ActionAppRead}

	ok, err := engine.Authorize(context.Background(), 10, 1, req)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 1, loader.calls)
	_, err = engine.Authorize(context.Background(), 10, 1, req)
	require.NoError(t, err)
	require.Equal(t, 1, loader.calls, "same version must hit local snapshot")

	versions.version = 2
	_, err = engine.Authorize(context.Background(), 10, 2, req)
	require.NoError(t, err)
	require.Equal(t, 2, loader.calls, "version change must reload policies")

	loader.err = errors.New("db down")
	engine.Invalidate(context.Background(), 10)
	ok, err = engine.Authorize(context.Background(), 10, 3, req)
	require.Error(t, err)
	require.False(t, ok, "policy load failure must fail closed")
}

func TestUnknownConditionOperatorFailsClosed(t *testing.T) {
	conds, err := ConditionsToJSON([]Condition{{Attribute: "kind", Operator: "eval", Value: "bot"}})
	require.NoError(t, err)
	rules := []Rule{{Resource: "*", Action: "*", Effect: EffectAllow, Conditions: []Condition{{Attribute: "kind", Operator: "eval", Value: "bot"}}}}
	require.False(t, Evaluate(rules, Request{Kind: orm.KindBot, Action: ActionAppRead, Resource: ResourceApp}))
	require.NotEmpty(t, conds)
	_ = json.Unmarshal(conds, &[]Condition{})
}

func TestKindServiceAndBotSharePolicyEngine(t *testing.T) {
	serviceRules := DefaultPolicies(1, 1, orm.KindService)
	botRules := DefaultPolicies(1, 1, orm.KindBot)
	req := runtimeReq(1, 1, 2, orm.KindService, []string{ActionMessageSend}, ActionMessageSend, ResourceConversation)
	require.Equal(t, Evaluate(serviceRules, req), Evaluate(botRules, req))
}
