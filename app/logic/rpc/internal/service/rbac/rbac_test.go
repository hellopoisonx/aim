package rbac

import (
	"context"
	"errors"
	"testing"

	casbinmodel "github.com/casbin/casbin/v3/model"
	"github.com/casbin/casbin/v3/persist"

	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"
)

func testSubject(t *testing.T, userType shareduser.Type, id int64) string {
	t.Helper()
	sub, err := Subject(userType, id)
	if err != nil {
		t.Fatalf("subject: %v", err)
	}

	return sub
}

func TestSubjectRejectsUnknownType(t *testing.T) {
	if _, err := Subject(shareduser.Type("robot"), 1); err == nil {
		t.Fatal("unknown user type must not map to a subject")
	}
}

type memoryAdapter struct {
	rules [][]string // {ptype, sub, role, dom}
}

func (a *memoryAdapter) LoadPolicy(m casbinmodel.Model) error {
	for _, rule := range a.rules {
		if err := persist.LoadPolicyArray(rule, m); err != nil {
			return err
		}
	}
	return nil
}

func (a *memoryAdapter) SavePolicy(casbinmodel.Model) error { return nil }

func (a *memoryAdapter) AddPolicy(_ string, ptype string, rule []string) error {
	a.rules = append(a.rules, append([]string{ptype}, rule...))
	return nil
}

func (a *memoryAdapter) RemovePolicy(_ string, ptype string, rule []string) error {
	return a.RemoveFilteredPolicy("", ptype, 0, append([]string{""}, rule...)[1:]...)
}

func (a *memoryAdapter) RemoveFilteredPolicy(_ string, ptype string, fieldIndex int, fieldValues ...string) error {
	kept := a.rules[:0]
	for _, row := range a.rules {
		if row[0] != ptype || !matchesFilter(row[1:], fieldIndex, fieldValues) {
			kept = append(kept, row)
		}
	}
	a.rules = kept
	return nil
}

func (a *memoryAdapter) AddPolicies(_ string, ptype string, rules [][]string) error {
	for _, rule := range rules {
		a.rules = append(a.rules, append([]string{ptype}, rule...))
	}
	return nil
}

func (a *memoryAdapter) RemovePolicies(_ string, ptype string, rules [][]string) error {
	for _, rule := range rules {
		_ = a.RemovePolicy("", ptype, rule)
	}
	return nil
}

func matchesFilter(rule []string, fieldIndex int, fieldValues []string) bool {
	for i, value := range fieldValues {
		column := fieldIndex + i
		if value == "" {
			continue
		}
		if column >= len(rule) || rule[column] != value {
			return false
		}
	}
	return true
}

func newTestEnforcer(t *testing.T, adapter persist.Adapter) *Enforcer {
	t.Helper()

	enforcer, err := New(adapter)
	if err != nil {
		t.Fatalf("new enforcer: %v", err)
	}
	return enforcer
}

func TestAuthorizeMatrix(t *testing.T) {
	ctx := context.Background()
	enforcer := newTestEnforcer(t, nil)

	conv := Domain(42)
	owner := testSubject(t, shareduser.TypeHuman, 1)
	admin := testSubject(t, shareduser.TypeHuman, 2)
	member := testSubject(t, shareduser.TypeHuman, 3)
	stranger := testSubject(t, shareduser.TypeHuman, 4)

	for sub, role := range map[string]sharedconversation.Role{owner: sharedconversation.RoleOwner, admin: sharedconversation.RoleAdmin, member: sharedconversation.RoleMember} {
		if err := enforcer.AssignRole(ctx, sub, conv, role); err != nil {
			t.Fatalf("assign %s: %v", role, err)
		}
	}

	cases := []struct {
		sub  string
		act  string
		want bool
	}{
		{owner, ActionGroupOwn, true},
		{owner, ActionGroupManage, true},
		{owner, ActionMessageSend, true},
		{admin, ActionGroupOwn, false},
		{admin, ActionGroupManage, true},
		{admin, ActionMessageSend, true},
		{member, ActionGroupOwn, false},
		{member, ActionGroupManage, false},
		{member, ActionMessageSend, true},
		{stranger, ActionMessageSend, false},
		{stranger, ActionGroupManage, false},
	}

	for _, tc := range cases {
		allowed, err := enforcer.Authorize(ctx, tc.sub, conv, ObjectConversation, tc.act)
		if err != nil {
			t.Fatalf("authorize %s %s: %v", tc.sub, tc.act, err)
		}
		if allowed != tc.want {
			t.Errorf("authorize %s %s = %v, want %v", tc.sub, tc.act, allowed, tc.want)
		}
	}
}

func TestAuthorizeIsDomainScoped(t *testing.T) {
	ctx := context.Background()
	enforcer := newTestEnforcer(t, nil)

	member := testSubject(t, shareduser.TypeHuman, 7)
	if err := enforcer.AssignRole(ctx, member, Domain(1), sharedconversation.RoleMember); err != nil {
		t.Fatalf("assign: %v", err)
	}

	allowed, err := enforcer.Authorize(ctx, member, Domain(2), ObjectConversation, ActionMessageSend)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if allowed {
		t.Fatal("role in conv:1 must not grant anything in conv:2")
	}
}

func TestBotSubjectUsesSameMatrix(t *testing.T) {
	ctx := context.Background()
	enforcer := newTestEnforcer(t, nil)

	bot := testSubject(t, shareduser.TypeBot, 9)
	if err := enforcer.AssignRole(ctx, bot, Domain(5), sharedconversation.RoleAdmin); err != nil {
		t.Fatalf("assign: %v", err)
	}

	manage, err := enforcer.Authorize(ctx, bot, Domain(5), ObjectConversation, ActionGroupManage)
	if err != nil {
		t.Fatalf("authorize admin: %v", err)
	}
	if !manage {
		t.Error("bot admin must be able to group.manage")
	}

	own, err := enforcer.Authorize(ctx, bot, Domain(5), ObjectConversation, ActionGroupOwn)
	if err != nil {
		t.Fatalf("authorize own: %v", err)
	}
	if own {
		t.Error("bot admin must not be able to group.own")
	}
}

func TestRoleMutationPersistsThroughAdapter(t *testing.T) {
	ctx := context.Background()
	adapter := &memoryAdapter{}
	enforcer := newTestEnforcer(t, adapter)

	conv := Domain(11)
	sub := testSubject(t, shareduser.TypeHuman, 3)

	if err := enforcer.AssignRole(ctx, sub, conv, sharedconversation.RoleAdmin); err != nil {
		t.Fatalf("assign admin: %v", err)
	}

	hasAdmin, err := enforcer.HasRole(ctx, sub, conv, sharedconversation.RoleAdmin)
	if err != nil {
		t.Fatalf("has admin: %v", err)
	}
	if !hasAdmin {
		t.Error("expected admin role after assign")
	}
	hasOwner, err := enforcer.HasRole(ctx, sub, conv, sharedconversation.RoleOwner)
	if err != nil {
		t.Fatalf("has owner: %v", err)
	}
	if hasOwner {
		t.Error("assigning admin must not grant owner")
	}

	// A fresh enforcer over the same store must see the same assignment.
	reloaded := newTestEnforcer(t, adapter)
	allowed, err := reloaded.Authorize(ctx, sub, conv, ObjectConversation, ActionGroupManage)
	if err != nil {
		t.Fatalf("authorize reloaded: %v", err)
	}
	if !allowed {
		t.Error("reloaded enforcer lost the persisted role")
	}

	if err := enforcer.ClearConversation(ctx, conv); err != nil {
		t.Fatalf("clear conversation: %v", err)
	}
	if len(adapter.rules) != 0 {
		t.Errorf("adapter still holds %d rules after clear", len(adapter.rules))
	}
}

func TestReplaceConversationRolesReplacesDomainInBatch(t *testing.T) {
	ctx := context.Background()
	adapter := &memoryAdapter{}
	enforcer := newTestEnforcer(t, adapter)

	conv := Domain(31)
	owner := testSubject(t, shareduser.TypeHuman, 1)
	member := testSubject(t, shareduser.TypeHuman, 2)
	if err := enforcer.AssignRole(ctx, owner, conv, sharedconversation.RoleAdmin); err != nil {
		t.Fatalf("seed admin: %v", err)
	}

	err := enforcer.ReplaceConversationRoles(ctx, conv, []RoleAssignment{
		{Subject: owner, Role: sharedconversation.RoleOwner},
		{Subject: member, Role: sharedconversation.RoleMember},
		{Subject: member, Role: sharedconversation.RoleMember}, // duplicate is ignored
	})
	if err != nil {
		t.Fatalf("replace roles: %v", err)
	}

	if ok, _ := enforcer.HasRole(ctx, owner, conv, sharedconversation.RoleOwner); !ok {
		t.Fatal("owner rule missing after replace")
	}
	if ok, _ := enforcer.HasRole(ctx, owner, conv, sharedconversation.RoleAdmin); ok {
		t.Fatal("stale admin rule kept after replace")
	}
	if ok, _ := enforcer.HasRole(ctx, member, conv, sharedconversation.RoleMember); !ok {
		t.Fatal("member rule missing after replace")
	}
	if got := len(adapter.rules); got != 2 {
		t.Fatalf("adapter holds %d rules, want 2", got)
	}

	// The persisted rules survive a reload and stay scoped to this domain.
	reloaded := newTestEnforcer(t, adapter)
	if ok, _ := reloaded.HasRole(ctx, owner, conv, sharedconversation.RoleOwner); !ok {
		t.Fatal("reloaded enforcer lost owner role")
	}

	if err := enforcer.ReplaceConversationRoles(ctx, conv, nil); err != nil {
		t.Fatalf("clear via replace: %v", err)
	}
	if got := len(adapter.rules); got != 0 {
		t.Fatalf("adapter holds %d rules after empty replace, want 0", got)
	}
	if ok, _ := enforcer.HasRole(ctx, owner, conv, sharedconversation.RoleOwner); ok {
		t.Fatal("in-memory owner rule kept after empty replace")
	}
}

type failingBatchAdapter struct {
	*memoryAdapter
	addErr error
}

func (a *failingBatchAdapter) AddPolicies(string, string, [][]string) error {
	return a.addErr
}

// A failed batch insert after the clear must leave the domain without rules
// (fail closed) in both memory and storage.
func TestReplaceConversationRolesFailsClosedOnBatchWriteError(t *testing.T) {
	ctx := context.Background()
	base := &memoryAdapter{}
	adapter := &failingBatchAdapter{memoryAdapter: base}
	enforcer := newTestEnforcer(t, adapter)

	conv := Domain(41)
	owner := testSubject(t, shareduser.TypeHuman, 1)
	member := testSubject(t, shareduser.TypeHuman, 2)
	if err := enforcer.AssignRole(ctx, owner, conv, sharedconversation.RoleOwner); err != nil {
		t.Fatalf("seed role: %v", err)
	}

	adapter.addErr = errors.New("db batch insert failed")
	err := enforcer.ReplaceConversationRoles(ctx, conv, []RoleAssignment{
		{Subject: owner, Role: sharedconversation.RoleOwner},
		{Subject: member, Role: sharedconversation.RoleMember},
	})
	if err == nil {
		t.Fatal("replace with failing batch write must return an error")
	}

	if ok, _ := enforcer.HasRole(ctx, owner, conv, sharedconversation.RoleOwner); ok {
		t.Fatal("in-memory old role survived a failed replace")
	}
	reloaded := newTestEnforcer(t, base)
	if ok, _ := reloaded.HasRole(ctx, owner, conv, sharedconversation.RoleOwner); ok {
		t.Fatal("persisted old role survived a failed replace")
	}
}

func TestExternalSubjectMapsToExternalPrincipal(t *testing.T) {
	sub, err := Subject(shareduser.TypeExternal, 12)
	if err != nil {
		t.Fatalf("subject: %v", err)
	}
	if sub != "external:12" {
		t.Fatalf("subject = %q, want external:12", sub)
	}
}
