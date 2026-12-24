// Package authz is the OpenAPI ABAC policy engine. Rules are default-deny,
// explicit deny wins, and token scopes are evaluated as request attributes.
package authz

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
)

const (
	EffectAllow = "allow"
	EffectDeny  = "deny"

	ResourceApp          = "app"
	ResourceCredential   = "credential"
	ResourceInstallation = "installation"
	ResourcePolicy       = "policy"
	ResourceConversation = "conversation"
	ResourceWebhook      = "webhook"
	ResourceEvent        = "event"
	ResourceAll          = "*"

	ActionAppRead             = "app.read"
	ActionAppUpdate           = "app.update"
	ActionAppDelete           = "app.delete"
	ActionCredentialManage    = "credential.manage" //nolint:gosec // action name, not a secret
	ActionInstallationManage  = "installation.manage"
	ActionPolicyManage        = "policy.manage"
	ActionConversationList    = "conversation.list"
	ActionConversationHistory = "conversation.history"
	ActionConversationMembers = "conversation.members"
	ActionMessageSend         = "message.send"
	ActionReceiptRead         = "receipt.read"
	ActionReceiptWrite        = "receipt.write"
	ActionAttachmentDownload  = "attachment.download"
	ActionWebhookManage       = "webhook.manage"
	ActionWebhookSubscribe    = "webhook.subscribe"
	ActionEventMessageCreated = "event.message.created"

	AttrScopes             = "scopes"
	AttrInstallationStatus = "installation_status"
	AttrCredentialStatus   = "credential_status" //nolint:gosec // attribute name, not a secret

	OperatorEq          = "eq"
	OperatorNe          = "ne"
	OperatorIn          = "in"
	OperatorNotIn       = "not_in"
	OperatorPrefix      = "prefix"
	OperatorSuffix      = "suffix"
	OperatorContains    = "contains"
	OperatorNotContains = "not_contains"
	OperatorExists      = "exists"
	OperatorNotExists   = "not_exists"
)

type Condition struct {
	Attribute string `json:"attribute"`
	Operator  string `json:"operator"`
	Value     string `json:"value"`
}

type Rule struct {
	Subject    string
	Resource   string
	Action     string
	Effect     string
	Priority   int32
	Conditions []Condition
}

type Request struct {
	Subject            string
	AppID              int64
	OwnerUserID        int64
	Kind               string
	CredentialID       int64
	Scopes             []string
	Resource           string
	Action             string
	ResourceOwnerID    int64
	ConversationID     int64
	InstallationStatus string
	CredentialStatus   string
	WebhookEnabled     bool
}
type PolicyLoader interface {
	ListPolicies(ctx context.Context, appID int64) ([]orm.OpenAPIPolicy, error)
}

// VersionReader optionally supplies the shared policy version (Redis in
// production). A missing reader falls back to the app row's policy_version.
type VersionReader interface {
	Get(ctx context.Context, appID int64) (int64, error)
}

type cacheEntry struct {
	version int64
	rules   []Rule
}

type Engine struct {
	loader   PolicyLoader
	versions VersionReader
	mu       sync.RWMutex
	cache    map[int64]cacheEntry
}

func NewEngine(loader PolicyLoader, versions VersionReader) *Engine {
	return &Engine{loader: loader, versions: versions, cache: make(map[int64]cacheEntry)}
}

func (e *Engine) Invalidate(_ context.Context, appID int64) {
	e.mu.Lock()
	delete(e.cache, appID)
	e.mu.Unlock()
}

// Authorize returns the ABAC decision. Any load or version error is fail-closed.
func (e *Engine) Authorize(ctx context.Context, appID, fallbackVersion int64, req Request) (bool, error) {
	if e == nil || e.loader == nil {
		return false, fmt.Errorf("authz: policy loader is not configured")
	}
	version := fallbackVersion
	if e.versions != nil {
		if v, err := e.versions.Get(ctx, appID); err == nil {
			version = v
		}
	}
	e.mu.RLock()
	entry, ok := e.cache[appID]
	e.mu.RUnlock()
	if !ok || entry.version != version {
		policies, err := e.loader.ListPolicies(ctx, appID)
		if err != nil {
			return false, fmt.Errorf("authz: load policies for app %d: %w", appID, err)
		}
		rules := make([]Rule, 0, len(policies))
		for _, policy := range policies {
			var conditions []Condition
			if len(policy.Conditions) > 0 {
				if err := json.Unmarshal(policy.Conditions, &conditions); err != nil {
					return false, fmt.Errorf("authz: decode policy %d conditions: %w", policy.ID, err)
				}
			}
			rules = append(rules, Rule{
				Subject: policy.Subject, Resource: policy.Resource, Action: policy.Action,
				Effect: policy.Effect, Priority: policy.Priority, Conditions: conditions,
			})
		}
		e.mu.Lock()
		e.cache[appID] = cacheEntry{version: version, rules: rules}
		e.mu.Unlock()
		entry = cacheEntry{version: version, rules: rules}
	}
	return Evaluate(entry.rules, req), nil
}

// Evaluate applies default deny and explicit-deny-wins semantics.
func Evaluate(rules []Rule, req Request) bool {
	allowed := false
	for _, rule := range rules {
		if !subjectMatches(rule.Subject, req.Subject) ||
			!resourceMatches(rule.Resource, req.Resource) ||
			!actionMatches(rule.Action, req.Action) {
			continue
		}
		if !conditionsMatch(rule.Conditions, req) {
			continue
		}
		effect := strings.ToLower(strings.TrimSpace(rule.Effect))
		if effect == EffectDeny {
			return false
		}
		if effect == EffectAllow {
			allowed = true
		}
	}
	return allowed
}

func reqAttr(req Request, name string) string {
	switch name {
	case "subject":
		return req.Subject
	case "app_id":
		return strconv.FormatInt(req.AppID, 10)
	case "owner_user_id":
		return strconv.FormatInt(req.OwnerUserID, 10)
	case "kind":
		return req.Kind
	case "credential_id":
		return strconv.FormatInt(req.CredentialID, 10)
	case "resource":
		return req.Resource
	case "resource_owner_id":
		return strconv.FormatInt(req.ResourceOwnerID, 10)
	case "conversation_id":
		return strconv.FormatInt(req.ConversationID, 10)
	case AttrInstallationStatus:
		return req.InstallationStatus
	case AttrCredentialStatus:
		return req.CredentialStatus
	case "webhook_enabled":
		return strconv.FormatBool(req.WebhookEnabled)
	case "action":
		return req.Action
	case AttrScopes:
		return strings.Join(req.Scopes, ",")
	default:
		return ""
	}
}

func subjectMatches(pattern, subject string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || pattern == "*" {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(subject, prefix)
	}
	return pattern == subject
}

func resourceMatches(pattern, resource string) bool {
	return wildcardMatch(pattern, resource)
}

func actionMatches(pattern, action string) bool {
	return wildcardMatch(pattern, action)
}

func wildcardMatch(pattern, value string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || pattern == "*" {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(value, prefix)
	}
	return pattern == value
}

func conditionsMatch(conditions []Condition, req Request) bool {
	for _, condition := range conditions {
		if !conditionMatch(condition, req) {
			return false
		}
	}
	return true
}

func conditionMatch(condition Condition, req Request) bool {
	attr := strings.TrimSpace(condition.Attribute)
	value := condition.Value
	got := reqAttr(req, attr)
	operator := strings.TrimSpace(condition.Operator)
	switch operator {
	case OperatorEq:
		return got == value
	case OperatorNe:
		return got != value
	case OperatorIn:
		return slices.Contains(strings.Split(value, ","), got)
	case OperatorNotIn:
		return !slices.Contains(strings.Split(value, ","), got)
	case OperatorPrefix:
		return strings.HasPrefix(got, value)
	case OperatorSuffix:
		return strings.HasSuffix(got, value)
	case OperatorContains:
		if attr == AttrScopes {
			return slices.Contains(req.Scopes, value)
		}
		return strings.Contains(got, value)
	case OperatorNotContains:
		if attr == AttrScopes {
			return !slices.Contains(req.Scopes, value)
		}
		return !strings.Contains(got, value)
	case OperatorExists:
		return got != ""
	case OperatorNotExists:
		return got == ""
	default:
		// Unknown operators are rejected rather than interpreted.
		return false
	}
}

// DefaultPolicies returns the initial configurable policy template. The owner
// may manage the app; credentials receive runtime actions only when their
// scope carries the corresponding action and the target installation is active.
func DefaultPolicies(appID, ownerUserID int64, kind string) []Rule {
	owner := fmt.Sprintf("user:%d", ownerUserID)
	app := fmt.Sprintf("app:%d", appID)
	rules := []Rule{
		{Subject: owner, Resource: ResourceAll, Action: "*", Effect: EffectAllow, Priority: 100},
		{
			Subject: "app:" + strconv.FormatInt(appID, 10), Resource: ResourceEvent,
			Action: ActionEventMessageCreated, Effect: EffectAllow, Priority: 10,
		},
	}
	credential := "credential:*" //nolint:gosec // subject wildcard, not a secret
	scope := func(action string) []Condition {
		return []Condition{{Attribute: AttrScopes, Operator: OperatorContains, Value: action}}
	}
	conversationActions := []string{
		ActionConversationHistory, ActionConversationMembers, ActionMessageSend,
		ActionReceiptRead, ActionReceiptWrite, ActionAttachmentDownload,
	}
	rules = append(rules, Rule{
		Subject: credential, Resource: ResourceConversation, Action: ActionConversationList,
		Effect: EffectAllow, Priority: 10, Conditions: scope(ActionConversationList),
	})
	for _, action := range conversationActions {
		conditions := append(scope(action), Condition{
			Attribute: AttrInstallationStatus, Operator: OperatorEq, Value: orm.InstallationActive,
		})
		rules = append(rules, Rule{
			Subject: credential, Resource: ResourceConversation, Action: action,
			Effect: EffectAllow, Priority: 10, Conditions: conditions,
		})
	}
	rules = append(rules, Rule{
		Subject: credential, Resource: ResourceApp, Action: ActionAppRead,
		Effect: EffectAllow, Priority: 10,
	})
	rules = append(rules, Rule{
		Subject: credential, Resource: ResourceWebhook, Action: ActionWebhookManage,
		Effect: EffectAllow, Priority: 10, Conditions: scope(ActionWebhookManage),
	})
	rules = append(rules, Rule{
		Subject: credential, Resource: ResourceEvent, Action: ActionWebhookSubscribe,
		Effect: EffectAllow, Priority: 10, Conditions: scope(ActionWebhookSubscribe),
	})
	_ = app
	_ = kind // kind chooses the template; service and bot share this action set.
	return rules
}

// ConditionsToJSON is the canonical serialization for persistence.
func ConditionsToJSON(conditions []Condition) ([]byte, error) {
	if conditions == nil {
		conditions = []Condition{}
	}
	return json.Marshal(conditions)
}

// WithAction returns a copy carrying the action.
func (r Request) WithAction(action string) Request {
	r.Action = action
	return r
}
