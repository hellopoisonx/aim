// Package rbac decides conversation permissions with Casbin.
//
// Identity model:
//
//	subject  = "user:<id>" | "bot:<id>"   (a bot is never an owner)
//	domain   = "conv:<conversation id>"
//	object   = "conversation"
//	actions  = group.own | group.manage | message.send
//
// Role assignments (g rules) are persisted; the static policy (p) rules live in
// memory and are reseeded on every start, so the store only ever holds
// assignments.
package rbac

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"github.com/casbin/casbin/v3"
	casbinmodel "github.com/casbin/casbin/v3/model"
	"github.com/casbin/casbin/v3/persist"

	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"
)

const rolePrefix = "role:"

const (
	ObjectConversation = "conversation"
	ActionGroupOwn     = "group.own"
	ActionGroupManage  = "group.manage"
	ActionMessageSend  = "message.send"
)

// modelDefinition is the Casbin model: roles are scoped per conversation
// domain, and a policy rule applies when its domain is the requested one or
// the wildcard "*".
const modelDefinition = `
[request_definition]
r = sub, dom, obj, act

[policy_definition]
p = sub, dom, obj, act

[role_definition]
g = _, _, _

[policy_effect]
e = some(where (p.eft == allow))

[matchers]
m = g(r.sub, p.sub, r.dom) && (p.dom == "*" || p.dom == r.dom) && r.obj == p.obj && r.act == p.act
`

// staticRules is the permission matrix. The default is deny, so an admin
// simply has no group.own rule.
var staticRules = [][]string{
	{RoleSubject(sharedconversation.RoleOwner), "*", ObjectConversation, ActionGroupOwn},
	{RoleSubject(sharedconversation.RoleOwner), "*", ObjectConversation, ActionGroupManage},
	{RoleSubject(sharedconversation.RoleAdmin), "*", ObjectConversation, ActionGroupManage},
	{RoleSubject(sharedconversation.RoleOwner), "*", ObjectConversation, ActionMessageSend},
	{RoleSubject(sharedconversation.RoleAdmin), "*", ObjectConversation, ActionMessageSend},
	{RoleSubject(sharedconversation.RoleMember), "*", ObjectConversation, ActionMessageSend},
}

// RoleAssignment grants role to a validated subject inside one conversation
// domain.
type RoleAssignment struct {
	Subject string
	Role    sharedconversation.Role
}

// Authorizer is the conversation permission surface used by the logic services.
type Authorizer interface {
	// Authorize reports whether sub may perform act on obj in dom.
	Authorize(ctx context.Context, sub, dom, obj, act string) (bool, error)
	// AssignRole grants role to sub in dom.
	AssignRole(ctx context.Context, sub, dom string, role sharedconversation.Role) error
	// ReplaceConversationRoles rebuilds dom from assignments: it clears the
	// domain first so a failed batch write fails closed, then persists all
	// assignments in one batch.
	ReplaceConversationRoles(ctx context.Context, dom string, assignments []RoleAssignment) error
	// ClearConversation removes every assignment in dom.
	ClearConversation(ctx context.Context, dom string) error
	// HasRole reports whether sub holds role in dom.
	HasRole(ctx context.Context, sub, dom string, role sharedconversation.Role) (bool, error)
}

// Subject maps a validated user type to its Casbin subject, rejecting values
// outside the closed set instead of silently treating them as human.
func Subject(userType shareduser.Type, userID int64) (string, error) {
	switch userType {
	case shareduser.TypeHuman:
		return "user:" + strconv.FormatInt(userID, 10), nil
	case shareduser.TypeBot:
		return "bot:" + strconv.FormatInt(userID, 10), nil
	case shareduser.TypeExternal:
		return "external:" + strconv.FormatInt(userID, 10), nil
	}

	return "", fmt.Errorf("rbac: unknown user type %q", userType)
}

func Domain(conversationID int64) string {
	return "conv:" + strconv.FormatInt(conversationID, 10)
}

func RoleSubject(role sharedconversation.Role) string {
	return rolePrefix + string(role)
}

// Enforcer is the Casbin-backed Authorizer.
//
// Enforce holds a read lock: rule mutations rewrite model slices that a
// concurrent Enforce iterates.
type Enforcer struct {
	enforcer *casbin.Enforcer
	mu       sync.RWMutex
}

// New builds the enforcer and loads the persisted assignments through adapter.
func New(adapter persist.Adapter) (*Enforcer, error) {
	m, err := casbinmodel.NewModelFromString(modelDefinition)
	if err != nil {
		return nil, fmt.Errorf("rbac: build model: %w", err)
	}

	params := []any{m}
	if adapter != nil {
		params = append(params, adapter)
	}

	enforcer, err := casbin.NewEnforcer(params...)
	if err != nil {
		return nil, fmt.Errorf("rbac: create enforcer: %w", err)
	}

	// The static matrix is memory-only: persisting it would duplicate what every
	// start reseeds and would let a stale row outlive a policy change.
	enforcer.EnableAutoSave(false)
	if _, err := enforcer.AddPolicies(staticRules); err != nil {
		return nil, fmt.Errorf("rbac: seed static policy: %w", err)
	}
	enforcer.EnableAutoSave(true)

	return &Enforcer{enforcer: enforcer}, nil
}

func (a *Enforcer) Authorize(_ context.Context, sub, dom, obj, act string) (bool, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	allowed, err := a.enforcer.Enforce(sub, dom, obj, act)
	if err != nil {
		return false, fmt.Errorf("rbac: enforce %s %s %s %s: %w", sub, dom, obj, act, err)
	}

	return allowed, nil
}

func (a *Enforcer) AssignRole(_ context.Context, sub, dom string, role sharedconversation.Role) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if _, err := a.enforcer.AddGroupingPolicy(sub, RoleSubject(role), dom); err != nil {
		return fmt.Errorf("rbac: assign %s to %s in %s: %w", role, sub, dom, err)
	}

	return nil
}

// ReplaceConversationRoles replaces every role assignment in dom with one
// clear plus one batch insert. Clear-first preserves fail-closed semantics: if
// the batch write fails, the domain is left without roles instead of keeping a
// revoked assignment or a partially rebuilt policy.
func (a *Enforcer) ReplaceConversationRoles(_ context.Context, dom string, assignments []RoleAssignment) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	rules := make([][]string, 0, len(assignments))
	seen := make(map[string]struct{}, len(assignments))
	for _, assignment := range assignments {
		if assignment.Subject == "" {
			return fmt.Errorf("rbac: replace roles in %s: empty subject", dom)
		}
		roleSubject := RoleSubject(assignment.Role)
		key := assignment.Subject + "\x00" + roleSubject
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		rules = append(rules, []string{assignment.Subject, roleSubject, dom})
	}

	if _, err := a.enforcer.RemoveFilteredGroupingPolicy(2, dom); err != nil {
		return fmt.Errorf("rbac: clear domain %s: %w", dom, err)
	}
	if len(rules) == 0 {
		return nil
	}
	if _, err := a.enforcer.AddGroupingPolicies(rules); err != nil {
		return fmt.Errorf("rbac: replace roles in %s: %w", dom, err)
	}

	return nil
}

func (a *Enforcer) ClearConversation(_ context.Context, dom string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if _, err := a.enforcer.RemoveFilteredGroupingPolicy(2, dom); err != nil {
		return fmt.Errorf("rbac: clear domain %s: %w", dom, err)
	}

	return nil
}

func (a *Enforcer) HasRole(_ context.Context, sub, dom string, role sharedconversation.Role) (bool, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	ok, err := a.enforcer.HasGroupingPolicy(sub, RoleSubject(role), dom)
	if err != nil {
		return false, fmt.Errorf("rbac: has role %s for %s in %s: %w", role, sub, dom, err)
	}

	return ok, nil
}
