package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service/rbac"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/dao"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/hellopoisonx/aim/app/shared/rocketmq"
	"github.com/hellopoisonx/aim/app/shared/snowflake"
	"github.com/hellopoisonx/aim/app/shared/tracing"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"

	"github.com/zeromicro/go-zero/core/logc"
)

// Conversation vocabulary (types, member roles) lives in app/shared/conversation
// so the DAO and the service agree on one set of literals.
const (
	ConversationTypeDirect = sharedconversation.TypeDirect
	ConversationTypeGroup  = sharedconversation.TypeGroup

	MessageTypeSystem = sharedconversation.MessageTypeSystem

	MessageDirectionForward  = "forward"
	MessageDirectionBackward = "backward"
)

// Domain errors carry their biz code directly, so RPC handlers return them as-is
// and the error interceptor preserves the code without a hand-written converter.
var (
	ErrConversationNotFound = errorx.NewCodeError(errorx.CodeConversationNotFound, "conversation not found")
	ErrNotMember            = errorx.NewCodeError(errorx.CodeConversationNotMember, "not a member of the conversation")
	ErrConversationExists   = errorx.NewCodeError(errorx.CodeConversationExists, "conversation already exists")
	ErrNotGroupConversation = errorx.NewCodeError(errorx.CodeConversationNotGroup, "not a group conversation")
	ErrNotOwner             = errorx.NewCodeError(errorx.CodeConversationNotOwner, "not the group owner")
	ErrNotAdmin             = errorx.NewCodeError(errorx.CodeConversationNotAdmin, "not a group admin")
	ErrOwnerTarget          = errorx.NewCodeError(errorx.CodeConversationOwnerTarget, "target is the group owner")
	ErrOwnerMustTransfer    = errorx.NewCodeError(errorx.CodeConversationOwnerMustTransfer, "the group owner cannot leave; transfer ownership first")
)

// Actor is the member performing an operation on another member.
type Actor int64

// Target is the member an operation performed by an Actor applies to.
type Target int64

type ConversationQuerier interface {
	CreateConversation(ctx context.Context, conversationType sharedconversation.Type, creatorID int64, memberIDs []int64, name string, avatar string) (orm.Conversation, error)
	GetConversationByID(ctx context.Context, id int64) (orm.Conversation, error)
	GetConversationHistory(ctx context.Context, conversationID int64, cursor sharedconversation.MessageCursor, limit int32) ([]orm.Message, error)
	GetConversationMessages(ctx context.Context, conversationID int64, direction string, cursorID int64, limit int32) (MessagePage, error)
	GetConversationTimeline(ctx context.Context, conversationID int64, afterSeq int64, limit int32) (TimelinePage, error)
	GetConversationMembers(ctx context.Context, conversationID int64) ([]orm.ConversationMember, error)
	GetUserConversations(ctx context.Context, userID int64) ([]orm.Conversation, error)
	AddGroupMembers(ctx context.Context, conversationID, operatorID int64, newMemberIDs []int64) (orm.Conversation, error)
	RemoveGroupMembers(ctx context.Context, conversationID, operatorID int64, removeMemberIDs []int64) error
	LeaveGroup(ctx context.Context, conversationID, userID int64) error
	DismissGroup(ctx context.Context, conversationID, operatorID int64) error
	UpdateGroupInfo(ctx context.Context, conversationID, operatorID int64, name, avatar *string) (orm.Conversation, error)
	GrantGroupAdmin(ctx context.Context, conversationID int64, actor Actor, target Target) error
	RevokeGroupAdmin(ctx context.Context, conversationID int64, actor Actor, target Target) error
	TransferGroupOwner(ctx context.Context, conversationID int64, actor Actor, target Target) (orm.Conversation, error)
	GetConversationMembersDetail(ctx context.Context, conversationID int64) ([]MemberDetail, error)
	UpdateReadReceipt(ctx context.Context, conversationID int64, actor Actor, lastReadMessageID int64) (ReadState, error)
	ListConversationReadStates(ctx context.Context, conversationID int64) ([]ReadState, error)
}

// ReadState represents a member's last-read cursor in a conversation.
type ReadState struct {
	ConversationID    int64
	UserID            int64
	LastReadMessageID int64
	UpdatedAt         int64 // unix milliseconds
}

type MemberDetail struct {
	UserID   int64
	Email    string
	Avatar   string
	Name     string
	Role     string
	JoinedAt int64
}

type ConversationStore interface {
	CreateConversation(ctx context.Context, id int64, conversationType sharedconversation.Type, name, avatar string, creatorID int64) (orm.Conversation, error)
	GetConversation(ctx context.Context, id int64) (orm.Conversation, error)
	AddConversationMembers(ctx context.Context, conversationID, userID int64) (int64, error)
	AddConversationMemberWithRole(ctx context.Context, conversationID, userID int64, role sharedconversation.Role) (int64, error)
	AddConversationMembersBatch(ctx context.Context, conversationID int64, members []orm.ConversationMember) (int64, error)
	GetConversationMembers(ctx context.Context, conversationID int64) ([]orm.ConversationMember, error)
	GetConversationsByUserID(ctx context.Context, userID int64) ([]orm.Conversation, error)
	ListMessagesByConversation(ctx context.Context, conversationID int64, cursor sharedconversation.MessageCursor, limit int32) ([]orm.Message, error)
	ListMessagesAfterSeq(ctx context.Context, conversationID, afterSeq int64, limit int32) ([]orm.Message, error)
	ListMessagesBeforeSeq(ctx context.Context, conversationID, beforeSeq int64, limit int32) ([]orm.Message, error)
	GetMessageSeq(ctx context.Context, conversationID, messageID int64) (int64, error)
	CountMessagesByConversation(ctx context.Context, conversationID int64) (int64, error)
	GetDirectConversationByMembers(ctx context.Context, userID, peerID int64) (orm.Conversation, error)
	RemoveConversationMembers(ctx context.Context, conversationID int64, userIDs []int64) (int64, error)
	UpdateConversation(ctx context.Context, id int64, name, avatar *string) error
	UpdateConversationCreator(ctx context.Context, conversationID, creatorID int64) error
	UpdateConversationMemberRole(ctx context.Context, conversationID, userID int64, role sharedconversation.Role) (int64, error)
	DeactivateConversation(ctx context.Context, id int64) error
	DeleteConversation(ctx context.Context, id int64) error
	GetConversationCreator(ctx context.Context, id int64) (int64, error)
	IsConversationMember(ctx context.Context, conversationID, userID int64) (bool, error)
	GetConversationMembersDetail(ctx context.Context, conversationID int64) ([]dao.ConversationMemberDetail, error)
	InsertMessage(ctx context.Context, message orm.Message) (seq int64, conversationType string, err error)
	UpsertConversationReadState(ctx context.Context, conversationID, userID, lastReadMessageID int64) (orm.ConversationReadState, error)
	ListConversationReadStates(ctx context.Context, conversationID int64) ([]orm.ConversationReadState, error)
	// GetUserType resolves the principal type (human/bot) that prefixes an RBAC
	// subject.
	GetUserType(ctx context.Context, id int64) (string, error)
	// GetUserTypes resolves many principals in one query, keyed by user id.
	GetUserTypes(ctx context.Context, ids []int64) (map[int64]string, error)
}

// ConversationTxRunner starts a transaction whose callback receives a store
// bound to that transaction.
type ConversationTxRunner interface {
	WithTx(ctx context.Context, fn func(tx ConversationStore) error) error
}

// TransactionalConversationTxRunner additionally publishes an event atomically
// with the callback: the message becomes visible only when the transaction
// commits. It is implemented when RocketMQ transactional publishing is
// configured.
type TransactionalConversationTxRunner interface {
	WithEventTx(ctx context.Context, message rocketmq.TransactionalMessage, fn func(tx ConversationStore) error) error
}

// TransactionalConversationBatchTxRunner publishes multiple transactional
// messages atomically with the callback (used when a conversation mutation is
// both a system-message event and a search source change trigger).
type TransactionalConversationBatchTxRunner interface {
	TransactionalConversationTxRunner
	WithEventsTx(ctx context.Context, messages []rocketmq.TransactionalMessage, fn func(tx ConversationStore) error) error
}

type systemMessageContent struct {
	Event       string  `json:"event"`
	OperatorID  int64   `json:"operator_id"`
	TargetIDs   []int64 `json:"target_ids"`
	TargetNames []int64 `json:"target_names"`
}

// CacheInvalidator broadcasts cache deletions to every service instance that
// shares the same invalidation stream.
type CacheInvalidator interface {
	Invalidate(ctx context.Context, cacheName string, keys ...string) error
}

type ConversationService struct {
	store            ConversationStore
	txRunner         ConversationTxRunner
	idGen            *snowflake.Snowflake
	eventTopic       string
	searchTopic      string
	convCache        *sharedcache.TypedCache[orm.Conversation]
	membersCache     *sharedcache.TypedCache[[]orm.ConversationMember]
	timelineCache    TimelineCache
	authz            rbac.Authorizer
	cacheInvalidator CacheInvalidator
}

type ConversationServiceOption func(*ConversationService)

func WithConversationCaches(convCache *sharedcache.TypedCache[orm.Conversation], membersCache *sharedcache.TypedCache[[]orm.ConversationMember]) ConversationServiceOption {
	return func(s *ConversationService) {
		s.convCache = convCache
		s.membersCache = membersCache
	}
}

// WithConversationCacheInvalidator lets a conversation mutation clear caches
// owned by other services, such as core's conversation recipient cache.
func WithConversationCacheInvalidator(invalidator CacheInvalidator) ConversationServiceOption {
	return func(s *ConversationService) {
		s.cacheInvalidator = invalidator
	}
}

// WithTimelineCache installs the cache that keeps the recent messages of a
// conversation in Redis. Without it the timeline read always hits PostgreSQL.
func WithTimelineCache(cache TimelineCache) ConversationServiceOption {
	return func(s *ConversationService) {
		s.timelineCache = cache
	}
}

// WithTransactionalEvents publishes group management notifications on topic as
// RocketMQ transactional messages. It only takes effect together with a
// [TransactionalConversationTxRunner].
func WithTransactionalEvents(topic string) ConversationServiceOption {
	return func(s *ConversationService) {
		s.eventTopic = topic
	}
}

// WithSearchSourceEvents publishes conversation search source triggers on topic
// in the same local transaction as the mutation.
func WithSearchSourceEvents(topic string) ConversationServiceOption {
	return func(s *ConversationService) {
		s.searchTopic = topic
	}
}

func NewConversationService(store ConversationStore, authz rbac.Authorizer, idGen *snowflake.Snowflake, txRunner ConversationTxRunner, opts ...ConversationServiceOption) *ConversationService {
	svc := &ConversationService{store: store, txRunner: txRunner, idGen: idGen, authz: authz}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	return svc
}

func (s *ConversationService) InTx(ctx context.Context, fn func(tx ConversationStore) error) error {
	if s.txRunner == nil {
		return fmt.Errorf("database transaction runner not available")
	}
	return s.txRunner.WithTx(ctx, fn)
}

// withStore runs fn in a transaction when one is configured, otherwise against
// the plain store, so callers write the mutation once.
func (s *ConversationService) withStore(ctx context.Context, fn func(store ConversationStore) error) error {
	if s.txRunner == nil {
		return fn(s.store)
	}
	return s.txRunner.WithTx(ctx, fn)
}

func (s *ConversationService) transactionalEventsEnabled() bool {
	if s.eventTopic == "" {
		return false
	}

	_, ok := s.txRunner.(TransactionalConversationTxRunner)
	return ok
}

// inTxWithEvents runs fn inside a database transaction and publishes payload
// (when non-nil) and search source events transactionally in the same commit.
// Without a transactional runner it degrades to a plain transaction and no
// event is published.
func (s *ConversationService) inTxWithEvents(ctx context.Context, payload *events.TransferEvent, searchEvts []events.SearchSourceChangedEvent, fn func(tx ConversationStore) error) error {
	var messages []rocketmq.TransactionalMessage

	if payload != nil && s.transactionalEventsEnabled() {
		ev := *payload
		ev.TraceContextFields = tracing.InjectTraceContext(ctx)
		body, err := json.Marshal(ev)
		if err != nil {
			logc.Errorf(ctx, "failed to marshal conversation event: %v", err)
			return err
		}
		messages = append(messages, rocketmq.TransactionalMessage{
			Topic:    s.eventTopic,
			EventUID: conversationEventUID(ev.MessageID),
			Key:      strconv.FormatInt(ev.ConversationID, 10),
			Body:     body,
		})
	}
	if s.searchTopic != "" && len(searchEvts) > 0 {
		searchMessages, err := BuildSearchEventMessages(ctx, s.searchTopic, searchEvts)
		if err != nil {
			return err
		}
		messages = append(messages, searchMessages...)
	}

	if len(messages) == 0 {
		return s.withStore(ctx, fn)
	}
	if batch, ok := s.txRunner.(TransactionalConversationBatchTxRunner); ok {
		return batch.WithEventsTx(ctx, messages, fn)
	}
	if len(messages) == 1 && payload != nil {
		if runner, ok := s.txRunner.(TransactionalConversationTxRunner); ok {
			return runner.WithEventTx(ctx, messages[0], fn)
		}
	}
	return s.withStore(ctx, fn)
}

func (s *ConversationService) conversationSearchEvent(conversationID int64) events.SearchSourceChangedEvent {
	var gen IDGenerator
	if s.idGen != nil {
		gen = s.idGen
	}
	return newSearchSourceEvent(gen, events.SearchSourceConversation, numericSourceID(conversationID), events.SearchOpUpsert, 0)
}

// conversationEventUID is the deterministic event identity used by the
// transaction check-back.
func conversationEventUID(messageID int64) string {
	return "conversation.event:" + strconv.FormatInt(messageID, 10)
}

func memberUserIDs(members []orm.ConversationMember) []int64 {
	ids := make([]int64, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	return ids
}

func (s *ConversationService) getConversationRow(ctx context.Context, id int64) (orm.Conversation, error) {
	if s.convCache == nil {
		return s.store.GetConversation(ctx, id)
	}

	return s.convCache.Take(ctx, sharedcache.ConversationKey(id), func() (orm.Conversation, error) {
		return s.store.GetConversation(ctx, id)
	})
}

func (s *ConversationService) getConversationMemberRows(ctx context.Context, conversationID int64) ([]orm.ConversationMember, error) {
	if s.membersCache == nil {
		return s.store.GetConversationMembers(ctx, conversationID)
	}

	return s.membersCache.Take(ctx, sharedcache.ConversationMembersKey(conversationID), func() ([]orm.ConversationMember, error) {
		return s.store.GetConversationMembers(ctx, conversationID)
	})
}

func (s *ConversationService) buildSystemMessage(event string, operatorID int64, targetIDs []int64) []byte {
	content := systemMessageContent{
		Event:      event,
		OperatorID: operatorID,
		TargetIDs:  targetIDs,
	}
	data, _ := json.Marshal(content)
	return data
}

// insertSystemMessageTx writes the group system message and publishes its
// transfer event in one transaction. contentTargetIDs are named in the message
// body, notifyTargetIDs receive the event.
//
// With transactional publishing configured, the mutation and the event commit
// together and the system message travels the same path as a user message:
// the archive consumer allocates its seq, warms the timeline window and
// publishes the timeline event. Without transactional publishing the message is
// inserted inside the mutation transaction so local runs keep a record.
func (s *ConversationService) insertSystemMessageTx(ctx context.Context, conversationID, operatorID int64, event string, contentTargetIDs, notifyTargetIDs []int64, searchEvts []events.SearchSourceChangedEvent, mutate func(ConversationStore) error) error {
	messageID, err := s.idGen.NextID()
	if err != nil {
		return err
	}

	content := s.buildSystemMessage(event, operatorID, contentTargetIDs)

	if !s.transactionalEventsEnabled() {
		var seq int64
		err = s.InTx(ctx, func(tx ConversationStore) error {
			if err := mutate(tx); err != nil {
				return err
			}

			var insertErr error
			seq, _, insertErr = tx.InsertMessage(ctx, orm.Message{
				ID:             messageID,
				ConversationID: conversationID,
				SenderID:       0,
				MessageType:    MessageTypeSystem,
				Content:        content,
			})
			return insertErr
		})
		if err != nil {
			return err
		}

		s.recordTimelineLatest(ctx, conversationID, seq)
		return nil
	}

	return s.inTxWithEvents(ctx, &events.TransferEvent{
		MessageID:      messageID,
		ConversationID: conversationID,
		SenderID:       0,
		MessageType:    MessageTypeSystem,
		Content:        string(content),
		TargetUserIDs:  notifyTargetIDs,
		Timestamp:      time.Now().UnixMilli(),
		IsSystem:       true,
	}, searchEvts, mutate)
}

func (s *ConversationService) memberRole(ctx context.Context, conversationID, userID int64) (sharedconversation.Role, error) {
	if conversationID <= 0 {
		return "", errorx.NewCodeError(errorx.CodeBadInput, "conversation_id is required and must be positive")
	}
	if userID <= 0 {
		return "", errorx.NewCodeError(errorx.CodeBadInput, "user_id is required and must be positive")
	}
	members, err := s.getConversationMemberRows(ctx, conversationID)
	if err != nil {
		return "", err
	}
	for _, m := range members {
		if m.UserID == userID {
			if m.Role == "" {
				return sharedconversation.RoleMember, nil
			}
			return m.Role, nil
		}
	}
	return "", ErrNotMember
}

func (s *ConversationService) requireAct(ctx context.Context, conversationID, userID int64, act string) error {
	subject, err := s.rbacSubject(ctx, userID)
	if err != nil {
		return err
	}

	allowed, err := s.authz.Authorize(ctx, subject, rbac.Domain(conversationID), rbac.ObjectConversation, act)
	if err != nil {
		return err
	}
	if allowed {
		return nil
	}

	if act == rbac.ActionGroupOwn {
		return ErrNotOwner
	}

	return ErrNotAdmin
}

func (s *ConversationService) isBot(ctx context.Context, userID int64) (bool, error) {
	userType, err := s.userType(ctx, userID)
	if err != nil {
		return false, err
	}

	return userType == shareduser.TypeBot || userType == shareduser.TypeExternal, nil
}

func (s *ConversationService) rbacSubject(ctx context.Context, userID int64) (string, error) {
	userType, err := s.userType(ctx, userID)
	if err != nil {
		return "", err
	}

	return rbac.Subject(userType, userID)
}

// userType resolves a principal type, failing instead of defaulting when the
// stored value is outside the closed set.
func (s *ConversationService) userType(ctx context.Context, userID int64) (shareduser.Type, error) {
	raw, err := s.store.GetUserType(ctx, userID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return "", ErrNotMember
		}
		return "", err
	}

	return shareduser.ParseType(raw)
}

// roleSync selects how the post-commit step treats the conversation's RBAC
// rules.
type roleSync int

const (
	// rolesFromMembers rebuilds every assignment from conversation_members.
	rolesFromMembers roleSync = iota
	// rolesReset drops every assignment, for a conversation that no longer
	// grants anything.
	rolesReset
)

// postCommit applies the effects that cannot join the write transaction, once
// it has committed: cache invalidation followed by one authorizer rebuild.
//
// Cache invalidation stays best effort: entries self-heal through their TTL. The
// rebuild does not: it runs clear-then-assign so an interrupted rebuild denies
// the roles it could not write instead of keeping a revoked one, and its error
// goes to the caller. A conversation left without rules is rebuilt from
// conversation_members by the next successful mutation.
func (s *ConversationService) postCommit(ctx context.Context, conversationID int64, roles roleSync) error {
	if s.convCache != nil {
		_ = s.convCache.Del(ctx, sharedcache.ConversationKey(conversationID))
	}
	if s.membersCache != nil {
		_ = s.membersCache.Del(ctx, sharedcache.ConversationMembersKey(conversationID))
	}
	if s.cacheInvalidator != nil {
		_ = s.cacheInvalidator.Invalidate(ctx, sharedcache.NameConversationRecipients, sharedcache.ConversationRecipientsKey(conversationID))
	}

	dom := rbac.Domain(conversationID)
	if roles == rolesReset {
		if err := s.authz.ClearConversation(ctx, dom); err != nil {
			return fmt.Errorf("clear rbac roles of conversation %d: %w", conversationID, err)
		}
		return nil
	}

	if err := s.syncRoles(ctx, conversationID); err != nil {
		return fmt.Errorf("sync rbac roles of conversation %d: %w", conversationID, err)
	}

	return nil
}

// syncRoles replaces the conversation's assignments with the roles stored in
// conversation_members, the source of truth for who holds which role.
func (s *ConversationService) syncRoles(ctx context.Context, conversationID int64) error {
	members, err := s.store.GetConversationMembers(ctx, conversationID)
	if err != nil {
		return err
	}

	dom := rbac.Domain(conversationID)
	if len(members) == 0 {
		return s.authz.ReplaceConversationRoles(ctx, dom, nil)
	}

	ids := make([]int64, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	userTypes, err := s.store.GetUserTypes(ctx, ids)
	if err != nil {
		if clearErr := s.authz.ClearConversation(ctx, dom); clearErr != nil {
			return errors.Join(err, clearErr)
		}
		return err
	}

	assignments := make([]rbac.RoleAssignment, 0, len(members))
	var firstErr error
	for _, member := range members {
		rawType, ok := userTypes[member.UserID]
		if !ok {
			firstErr = errors.Join(firstErr, fmt.Errorf("user %d: %w", member.UserID, ErrNotMember))
			continue
		}
		userType, err := shareduser.ParseType(rawType)
		if err != nil {
			firstErr = errors.Join(firstErr, err)
			continue
		}
		subject, err := rbac.Subject(userType, member.UserID)
		if err != nil {
			firstErr = errors.Join(firstErr, err)
			continue
		}
		role := member.Role
		if role == "" {
			role = sharedconversation.RoleMember
		}
		assignments = append(assignments, rbac.RoleAssignment{Subject: subject, Role: role})
	}

	if firstErr != nil {
		if clearErr := s.authz.ClearConversation(ctx, dom); clearErr != nil {
			return errors.Join(firstErr, clearErr)
		}
		return firstErr
	}

	return s.authz.ReplaceConversationRoles(ctx, dom, assignments)
}

func (s *ConversationService) CreateConversation(ctx context.Context, conversationType sharedconversation.Type, creatorID int64, memberIDs []int64, name string, avatar string) (orm.Conversation, error) {
	if creatorID <= 0 {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "creator_id is required and must be positive")
	}

	if conversationType != ConversationTypeDirect && conversationType != ConversationTypeGroup {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "conversation_type must be 'direct' or 'group'")
	}

	name = strings.TrimSpace(name)

	if name == "" && conversationType == ConversationTypeGroup {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "name is required")
	}

	avatar = strings.TrimSpace(avatar)
	if avatar == "" {
		avatar = sharedconversation.DefaultAvatar
	}

	if len(memberIDs) == 0 {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "member_ids must not be empty")
	}

	if conversationType == ConversationTypeDirect && len(memberIDs) != 1 {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "direct conversation member_ids must contain exactly one peer user id")
	}

	deduped := make([]int64, 0, len(memberIDs)+1)
	seen := make(map[int64]struct{}, len(memberIDs)+1)
	found := false
	for _, id := range memberIDs {
		if id <= 0 {
			return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "member_ids must contain positive user ids")
		}

		if _, ok := seen[id]; ok {
			continue
		}

		seen[id] = struct{}{}
		deduped = append(deduped, id)

		if id == creatorID {
			found = true
		}
	}

	if !found {
		deduped = append(deduped, creatorID)
		seen[creatorID] = struct{}{}
	}

	memberIDs = deduped

	if conversationType == ConversationTypeDirect && len(memberIDs) != 2 {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "direct conversation must have exactly 2 members")
	}

	if conversationType == ConversationTypeDirect {
		existing, err := s.store.GetDirectConversationByMembers(ctx, memberIDs[0], memberIDs[1])
		if err == nil {
			return existing, nil
		}
		if !errors.Is(err, dao.ErrNotFound) {
			return orm.Conversation{}, err
		}
	}

	conversationID, err := s.idGen.NextID()
	if err != nil {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeInternal, "failed to generate conversation id")
	}

	var conv orm.Conversation
	err = s.inTxWithEvents(ctx, nil, []events.SearchSourceChangedEvent{s.conversationSearchEvent(conversationID)}, func(store ConversationStore) error {
		created, err := store.CreateConversation(ctx, conversationID, conversationType, name, avatar, creatorID)
		if err != nil {
			return err
		}
		conv = created

		now := time.Now()
		members := make([]orm.ConversationMember, 0, len(memberIDs))
		for _, memberID := range memberIDs {
			role := sharedconversation.RoleMember
			if memberID == creatorID {
				role = sharedconversation.RoleOwner
			}
			members = append(members, orm.ConversationMember{
				ConversationID: conv.ID,
				UserID:         memberID,
				Role:           role,
				JoinedAt:       now,
			})
		}
		if _, err := store.AddConversationMembersBatch(ctx, conv.ID, members); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return orm.Conversation{}, err
	}

	if err := s.postCommit(ctx, conv.ID, rolesFromMembers); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = s.withStore(cleanupCtx, func(store ConversationStore) error {
			if _, removeErr := store.RemoveConversationMembers(cleanupCtx, conv.ID, memberIDs); removeErr != nil {
				return removeErr
			}
			return store.DeleteConversation(cleanupCtx, conv.ID)
		})
		return orm.Conversation{}, err
	}

	return conv, nil
}

func (s *ConversationService) GetConversationByID(ctx context.Context, id int64) (orm.Conversation, error) {
	row, err := s.getConversationRow(ctx, id)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return orm.Conversation{}, ErrConversationNotFound
		}
		return orm.Conversation{}, err
	}

	return row, nil
}

const (
	defaultConversationHistoryLimit int32 = 50
	maxConversationHistoryLimit     int32 = 100
)

// NormalizeHistoryLimit resolves a caller-supplied page size to the one policy
// every history entry point uses: default 50, capped at 100.
func NormalizeHistoryLimit(limit int32) int32 {
	if limit <= 0 {
		return defaultConversationHistoryLimit
	}
	if limit > maxConversationHistoryLimit {
		return maxConversationHistoryLimit
	}
	return limit
}

func (s *ConversationService) GetConversationHistory(ctx context.Context, conversationID int64, cursor sharedconversation.MessageCursor, limit int32) ([]orm.Message, error) {
	limit = NormalizeHistoryLimit(limit)

	_, err := s.getConversationRow(ctx, conversationID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return nil, ErrConversationNotFound
		}
		return nil, err
	}

	messages, err := s.store.ListMessagesByConversation(ctx, conversationID, cursor, limit)
	if err != nil {
		return nil, err
	}

	return messages, nil
}

// MessagePage is one cursor-addressed read of a conversation. Messages are
// always ordered by seq ASC; NextCursorID is the newest message for forward
// pages and the oldest message for backward pages.
type MessagePage struct {
	Messages     []orm.Message
	NextCursorID int64
	HasMore      bool
}

// TimelinePage is one forward read of a conversation timeline.
type TimelinePage struct {
	Messages     []orm.Message
	NextCursor   int64
	LatestCursor int64
	HasMore      bool
}

// GetConversationMessages pages messages relative to cursorID. Forward returns
// messages newer than the cursor; backward returns messages older than the
// cursor (or the newest page when cursorID is zero). Both directions return
// seq ASC so a client can merge pages directly into a local cache.
func (s *ConversationService) GetConversationMessages(ctx context.Context, conversationID int64, direction string, cursorID int64, limit int32) (MessagePage, error) {
	if conversationID <= 0 {
		return MessagePage{}, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id is required and must be positive")
	}
	if cursorID < 0 {
		return MessagePage{}, errorx.NewCodeError(errorx.CodeBadInput, "cursor_id must not be negative")
	}
	direction = strings.ToLower(strings.TrimSpace(direction))
	if direction == "" {
		direction = MessageDirectionBackward
	}
	if direction != MessageDirectionForward && direction != MessageDirectionBackward {
		return MessagePage{}, errorx.NewCodeError(errorx.CodeBadInput, "direction must be forward or backward")
	}
	limit = NormalizeHistoryLimit(limit)

	var cursorSeq int64
	if cursorID > 0 {
		seq, err := s.store.GetMessageSeq(ctx, conversationID, cursorID)
		if err != nil {
			if errors.Is(err, dao.ErrNotFound) {
				return MessagePage{}, errorx.NewCodeError(errorx.CodeBadInput, "cursor_id not found in conversation")
			}
			return MessagePage{}, err
		}
		cursorSeq = seq
	}

	if direction == MessageDirectionForward {
		page, err := s.GetConversationTimeline(ctx, conversationID, cursorSeq, limit)
		if err != nil {
			return MessagePage{}, err
		}
		next := cursorID
		if len(page.Messages) > 0 {
			next = page.Messages[len(page.Messages)-1].ID
		}
		return MessagePage{Messages: page.Messages, NextCursorID: next, HasMore: page.HasMore}, nil
	}

	if _, err := s.store.GetConversation(ctx, conversationID); err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return MessagePage{}, ErrConversationNotFound
		}
		return MessagePage{}, err
	}
	messages, err := s.store.ListMessagesBeforeSeq(ctx, conversationID, cursorSeq, limit+1)
	if err != nil {
		return MessagePage{}, err
	}
	hasMore := len(messages) > int(limit)
	if hasMore {
		messages = messages[:limit]
	}
	for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
		messages[i], messages[j] = messages[j], messages[i]
	}
	next := cursorID
	if len(messages) > 0 {
		next = messages[0].ID
	}
	return MessagePage{Messages: messages, NextCursorID: next, HasMore: hasMore}, nil
}

// GetConversationTimeline lists messages archived after afterSeq, oldest first.
//
// A large group receives a cursor instead of the message body, so every member
// of such a group pulls the same rows. The archive step warms the timeline
// window with the message it just stored, and this read serves it from there.
//
// latest_cursor is read straight from the store instead of the conversation
// cache: a stale last_seq inside the cache TTL would report has_more=false
// while newer messages exist, and a large-group client would stop pulling.
func (s *ConversationService) GetConversationTimeline(ctx context.Context, conversationID int64, afterSeq int64, limit int32) (TimelinePage, error) {
	if conversationID <= 0 {
		return TimelinePage{}, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id is required and must be positive")
	}
	if afterSeq < 0 {
		return TimelinePage{}, errorx.NewCodeError(errorx.CodeBadInput, "after_cursor must not be negative")
	}
	limit = NormalizeHistoryLimit(limit)

	if page, ok := s.timelinePageFromWindow(ctx, conversationID, afterSeq, limit); ok {
		return page, nil
	}

	conv, err := s.store.GetConversation(ctx, conversationID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return TimelinePage{}, ErrConversationNotFound
		}
		return TimelinePage{}, err
	}

	messages, err := s.store.ListMessagesAfterSeq(ctx, conversationID, afterSeq, limit)
	if err != nil {
		return TimelinePage{}, err
	}

	// The database read warms the window as well: the next member of the group
	// then pulls the same rows from Redis.
	s.warmTimelineWindow(ctx, messages)
	s.recordTimelineLatest(ctx, conversationID, conv.LastSeq)

	page := TimelinePage{
		Messages:     messages,
		NextCursor:   afterSeq,
		LatestCursor: conv.LastSeq,
	}
	if len(messages) > 0 {
		page.NextCursor = messages[len(messages)-1].Seq
	}
	page.HasMore = page.NextCursor < page.LatestCursor

	return page, nil
}

// timelinePageFromWindow serves a timeline read from the warmed window.
//
// The window must cover the requested range without a hole: a gap means the
// window lost a message, and the database is the only safe source then.
// has_more compares the page against the archived high-water mark the archive
// and database reads record on the window, so a steady-state read answers
// without a follow-up database round trip. A missing or lagging mark falls back
// to the database instead of guessing.
func (s *ConversationService) timelinePageFromWindow(ctx context.Context, conversationID int64, afterSeq int64, limit int32) (TimelinePage, bool) {
	if s.timelineCache == nil {
		return TimelinePage{}, false
	}

	dirty, err := s.timelineCache.IsDirty(ctx, conversationID)
	if err != nil {
		logc.Alert(ctx, fmt.Sprintf("timeline window dirty check failed for conversation %d: %v", conversationID, err))
		return TimelinePage{}, false
	}
	if dirty {
		return TimelinePage{}, false
	}

	messages, _, err := s.timelineCache.Range(ctx, conversationID, afterSeq, limit)
	if err != nil {
		if !errors.Is(err, sharedcache.ErrNotFound) {
			logc.Alert(ctx, fmt.Sprintf("timeline window read failed for conversation %d: %v", conversationID, err))
		}
		return TimelinePage{}, false
	}
	if len(messages) == 0 {
		return TimelinePage{}, false
	}

	for i, msg := range messages {
		if msg.Seq != afterSeq+int64(i)+1 {
			return TimelinePage{}, false
		}
	}

	next := messages[len(messages)-1].Seq
	latest, err := s.timelineCache.Latest(ctx, conversationID)
	if err != nil {
		if !errors.Is(err, sharedcache.ErrNotFound) {
			logc.Alert(ctx, fmt.Sprintf("timeline window high-water read failed for conversation %d: %v", conversationID, err))
		}
		return TimelinePage{}, false
	}
	if latest < next {
		return TimelinePage{}, false
	}

	return TimelinePage{
		Messages:     messages,
		NextCursor:   next,
		LatestCursor: latest,
		HasMore:      next < latest,
	}, true
}

// warmTimelineWindow stores the messages of a database read back into the
// window. It is best effort: a failed warm only costs the next read a
// database round trip.
func (s *ConversationService) warmTimelineWindow(ctx context.Context, messages []orm.Message) {
	if s.timelineCache == nil || len(messages) == 0 {
		return
	}

	for _, msg := range messages {
		if err := s.timelineCache.Put(ctx, msg); err != nil {
			logc.Errorf(ctx, "failed to warm timeline window for conversation %d: %v", msg.ConversationID, err)
			if markErr := s.timelineCache.MarkDirty(ctx, msg.ConversationID); markErr != nil {
				logc.Errorf(ctx, "failed to mark conversation %d dirty: %v", msg.ConversationID, markErr)
			}
			return
		}
	}
}

// recordTimelineLatest stores the conversation's archived high-water seq on
// the window. A window hit uses it to answer has_more without a database round
// trip; a failed write only costs the next read a database fallback.
func (s *ConversationService) recordTimelineLatest(ctx context.Context, conversationID, seq int64) {
	if s.timelineCache == nil || seq <= 0 {
		return
	}

	if err := s.timelineCache.SetLatest(ctx, conversationID, seq); err != nil {
		logc.Alert(ctx, fmt.Sprintf("failed to record timeline high-water for conversation %d: %v", conversationID, err))
		if markErr := s.timelineCache.MarkDirty(ctx, conversationID); markErr != nil {
			logc.Alert(ctx, fmt.Sprintf("failed to mark conversation %d dirty: %v", conversationID, markErr))
		}
	}
}

func (s *ConversationService) GetConversationMembers(ctx context.Context, conversationID int64) ([]orm.ConversationMember, error) {
	_, err := s.getConversationRow(ctx, conversationID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return nil, ErrConversationNotFound
		}
		return nil, err
	}

	rows, err := s.getConversationMemberRows(ctx, conversationID)
	if err != nil {
		return nil, err
	}

	return rows, nil
}

func (s *ConversationService) IsMember(ctx context.Context, conversationID int64, userID int64) (bool, error) {
	members, err := s.GetConversationMembers(ctx, conversationID)
	if err != nil {
		return false, err
	}

	for _, m := range members {
		if m.UserID == userID {
			return true, nil
		}
	}

	return false, nil
}

func (s *ConversationService) GetUserConversations(ctx context.Context, userID int64) ([]orm.Conversation, error) {
	rows, err := s.store.GetConversationsByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}

	if rows == nil {
		return []orm.Conversation{}, nil
	}

	return rows, nil
}

func (s *ConversationService) AddGroupMembers(ctx context.Context, conversationID, operatorID int64, newMemberIDs []int64) (orm.Conversation, error) {
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return orm.Conversation{}, err
	}

	if conv.ConversationType != ConversationTypeGroup {
		return orm.Conversation{}, ErrNotGroupConversation
	}
	if err := s.requireAct(ctx, conversationID, operatorID, rbac.ActionGroupManage); err != nil {
		return orm.Conversation{}, err
	}

	for _, mid := range newMemberIDs {
		if mid <= 0 {
			return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "member_ids must contain positive user ids")
		}
	}

	// The notification body is fixed before the transaction opens, so the
	// recipient list is derived from the members visible right now plus the
	// requested ones; the writes below still re-read the members under the
	// transaction to decide what to insert.
	currentMembers, err := s.GetConversationMembers(ctx, conversationID)
	if err != nil {
		return orm.Conversation{}, err
	}
	targetUserIDs := memberUserIDs(currentMembers)
	seen := make(map[int64]struct{}, len(targetUserIDs))
	for _, id := range targetUserIDs {
		seen[id] = struct{}{}
	}
	for _, mid := range newMemberIDs {
		if _, ok := seen[mid]; ok {
			continue
		}
		seen[mid] = struct{}{}
		targetUserIDs = append(targetUserIDs, mid)
	}

	err = s.insertSystemMessageTx(ctx, conversationID, operatorID, "member_joined", newMemberIDs, targetUserIDs, []events.SearchSourceChangedEvent{s.conversationSearchEvent(conversationID)}, func(tx ConversationStore) error {
		existingMembers, err := tx.GetConversationMembers(ctx, conversationID)
		if err != nil {
			return err
		}

		existingSet := make(map[int64]struct{}, len(existingMembers))
		for _, m := range existingMembers {
			existingSet[m.UserID] = struct{}{}
		}

		now := time.Now()
		pending := make([]orm.ConversationMember, 0, len(newMemberIDs))
		for _, mid := range newMemberIDs {
			if _, ok := existingSet[mid]; ok {
				continue
			}
			existingSet[mid] = struct{}{}
			pending = append(pending, orm.ConversationMember{
				ConversationID: conversationID,
				UserID:         mid,
				Role:           sharedconversation.RoleMember,
				JoinedAt:       now,
			})
		}
		if len(pending) == 0 {
			return nil
		}
		_, err = tx.AddConversationMembersBatch(ctx, conversationID, pending)
		return err
	})
	if err != nil {
		return orm.Conversation{}, err
	}

	if err := s.postCommit(ctx, conversationID, rolesFromMembers); err != nil {
		return orm.Conversation{}, err
	}

	return s.GetConversationByID(ctx, conversationID)
}

func (s *ConversationService) RemoveGroupMembers(ctx context.Context, conversationID, operatorID int64, removeMemberIDs []int64) error {
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return err
	}

	if conv.ConversationType != ConversationTypeGroup {
		return ErrNotGroupConversation
	}
	if err := s.requireAct(ctx, conversationID, operatorID, rbac.ActionGroupManage); err != nil {
		return err
	}
	// Recipients are everyone still in the group before the removal commits.
	members, err := s.getConversationMemberRows(ctx, conversationID)
	if err != nil {
		return err
	}

	roles := make(map[int64]sharedconversation.Role, len(members))
	for _, m := range members {
		role := m.Role
		if role == "" {
			role = sharedconversation.RoleMember
		}
		roles[m.UserID] = role
	}
	operatorRole, ok := roles[operatorID]
	if !ok {
		return ErrNotMember
	}
	for _, uid := range removeMemberIDs {
		if uid <= 0 {
			return errorx.NewCodeError(errorx.CodeBadInput, "member_ids must contain positive user ids")
		}
		role, ok := roles[uid]
		if !ok {
			return ErrNotMember
		}
		if uid == operatorID {
			return errorx.NewCodeError(errorx.CodeBadInput, "cannot remove yourself; use leave group")
		}
		if role == sharedconversation.RoleOwner {
			return ErrOwnerTarget
		}
		if operatorRole == sharedconversation.RoleAdmin && role != sharedconversation.RoleMember {
			return ErrNotAdmin
		}
	}

	err = s.insertSystemMessageTx(ctx, conversationID, operatorID, "member_removed", removeMemberIDs, memberUserIDs(members), []events.SearchSourceChangedEvent{s.conversationSearchEvent(conversationID)}, func(tx ConversationStore) error {
		_, err := tx.RemoveConversationMembers(ctx, conversationID, removeMemberIDs)
		return err
	})
	if err != nil {
		return err
	}

	if err := s.postCommit(ctx, conversationID, rolesFromMembers); err != nil {
		return err
	}

	return nil
}

func (s *ConversationService) LeaveGroup(ctx context.Context, conversationID, userID int64) error {
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return err
	}

	if conv.ConversationType != ConversationTypeGroup {
		return ErrNotGroupConversation
	}
	if _, err := s.memberRole(ctx, conversationID, userID); err != nil {
		return err
	}
	if userID == conv.CreatorID {
		return ErrOwnerMustTransfer
	}

	// Recipients are everyone still in the group before the leave commits.
	members, err := s.GetConversationMembers(ctx, conversationID)
	if err != nil {
		return err
	}

	err = s.insertSystemMessageTx(ctx, conversationID, userID, "member_left", []int64{userID}, memberUserIDs(members), []events.SearchSourceChangedEvent{s.conversationSearchEvent(conversationID)}, func(tx ConversationStore) error {
		_, err := tx.RemoveConversationMembers(ctx, conversationID, []int64{userID})
		return err
	})
	if err != nil {
		return err
	}

	if err := s.postCommit(ctx, conversationID, rolesFromMembers); err != nil {
		return err
	}
	return nil
}

// RemoveDirectExternalMember removes an external shadow member from a direct
// conversation. It is idempotent: an already-removed shadow returns nil.
func (s *ConversationService) RemoveDirectExternalMember(ctx context.Context, conversationID, shadowUserID, operatorID int64) error {
	if conversationID <= 0 || shadowUserID <= 0 || operatorID <= 0 {
		return errorx.NewCodeError(errorx.CodeBadInput, "conversation_id, shadow_user_id and operator_id are required")
	}
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return err
	}
	if conv.ConversationType != ConversationTypeDirect {
		return ErrNotGroupConversation
	}
	if shadowUserID == operatorID {
		return errorx.NewCodeError(errorx.CodeBadInput, "operator must not be the external identity")
	}
	if _, err := s.memberRole(ctx, conversationID, operatorID); err != nil {
		return err
	}
	if _, err := s.memberRole(ctx, conversationID, shadowUserID); err != nil {
		if errors.Is(err, ErrNotMember) {
			return nil
		}
		return err
	}
	err = s.withStore(ctx, func(store ConversationStore) error {
		_, removeErr := store.RemoveConversationMembers(ctx, conversationID, []int64{shadowUserID})
		return removeErr
	})
	if err != nil {
		return err
	}
	return s.postCommit(ctx, conversationID, rolesFromMembers)
}

func (s *ConversationService) DismissGroup(ctx context.Context, conversationID, operatorID int64) error {
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return err
	}

	if conv.ConversationType != ConversationTypeGroup {
		return ErrNotGroupConversation
	}
	if err := s.requireAct(ctx, conversationID, operatorID, rbac.ActionGroupOwn); err != nil {
		return err
	}

	// Everyone in the group is notified before it is deactivated.
	members, err := s.GetConversationMembers(ctx, conversationID)
	if err != nil {
		return err
	}

	err = s.insertSystemMessageTx(ctx, conversationID, operatorID, "group_dismissed", nil, memberUserIDs(members), []events.SearchSourceChangedEvent{s.conversationSearchEvent(conversationID)}, func(tx ConversationStore) error {
		return tx.DeactivateConversation(ctx, conversationID)
	})
	if err != nil {
		return err
	}

	if err := s.postCommit(ctx, conversationID, rolesReset); err != nil {
		return err
	}
	return nil
}

func (s *ConversationService) UpdateGroupInfo(ctx context.Context, conversationID, operatorID int64, name, avatar *string) (orm.Conversation, error) {
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return orm.Conversation{}, err
	}

	if conv.ConversationType != ConversationTypeGroup {
		return orm.Conversation{}, ErrNotGroupConversation
	}
	if err := s.requireAct(ctx, conversationID, operatorID, rbac.ActionGroupManage); err != nil {
		return orm.Conversation{}, err
	}

	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if trimmed == "" {
			name = nil
		} else {
			name = &trimmed
		}
	}
	if avatar != nil {
		trimmed := strings.TrimSpace(*avatar)
		if trimmed == "" {
			avatar = nil
		} else {
			avatar = &trimmed
		}
	}
	if name == nil && avatar == nil {
		return conv, nil
	}

	// A combined rename and avatar change is announced as the rename; the
	// avatar travels in the conversation row the client refetches.
	eventType := "group_avatar_changed"
	if name != nil {
		eventType = "group_renamed"
	}

	members, err := s.GetConversationMembers(ctx, conversationID)
	if err != nil {
		return orm.Conversation{}, err
	}

	err = s.insertSystemMessageTx(ctx, conversationID, operatorID, eventType, nil, memberUserIDs(members), []events.SearchSourceChangedEvent{s.conversationSearchEvent(conversationID)}, func(tx ConversationStore) error {
		return tx.UpdateConversation(ctx, conversationID, name, avatar)
	})
	if err != nil {
		return orm.Conversation{}, err
	}

	if err := s.postCommit(ctx, conversationID, rolesFromMembers); err != nil {
		return orm.Conversation{}, err
	}
	return s.GetConversationByID(ctx, conversationID)
}

func (s *ConversationService) GrantGroupAdmin(ctx context.Context, conversationID int64, actor Actor, target Target) error {
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return err
	}
	if conv.ConversationType != ConversationTypeGroup {
		return ErrNotGroupConversation
	}
	if err := s.requireAct(ctx, conversationID, int64(actor), rbac.ActionGroupOwn); err != nil {
		return err
	}
	if int64(target) == int64(actor) {
		return errorx.NewCodeError(errorx.CodeBadInput, "owner cannot grant admin to self")
	}
	targetRole, err := s.memberRole(ctx, conversationID, int64(target))
	if err != nil {
		return err
	}
	if targetRole == sharedconversation.RoleOwner {
		return ErrOwnerTarget
	}
	if targetRole == sharedconversation.RoleAdmin {
		return s.postCommit(ctx, conversationID, rolesFromMembers)
	}
	if targetRole != sharedconversation.RoleMember {
		return ErrNotMember
	}
	rows, err := s.store.UpdateConversationMemberRole(ctx, conversationID, int64(target), sharedconversation.RoleAdmin)
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrNotMember
	}
	if err := s.postCommit(ctx, conversationID, rolesFromMembers); err != nil {
		return err
	}
	return nil
}

func (s *ConversationService) RevokeGroupAdmin(ctx context.Context, conversationID int64, actor Actor, target Target) error {
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return err
	}
	if conv.ConversationType != ConversationTypeGroup {
		return ErrNotGroupConversation
	}
	if err := s.requireAct(ctx, conversationID, int64(actor), rbac.ActionGroupOwn); err != nil {
		return err
	}
	if int64(target) == int64(actor) {
		return errorx.NewCodeError(errorx.CodeBadInput, "owner cannot revoke self")
	}
	targetRole, err := s.memberRole(ctx, conversationID, int64(target))
	if err != nil {
		return err
	}
	if targetRole == sharedconversation.RoleOwner {
		return ErrOwnerTarget
	}
	if targetRole == sharedconversation.RoleMember {
		return s.postCommit(ctx, conversationID, rolesFromMembers)
	}
	if targetRole != sharedconversation.RoleAdmin {
		return ErrNotMember
	}
	rows, err := s.store.UpdateConversationMemberRole(ctx, conversationID, int64(target), sharedconversation.RoleMember)
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrNotMember
	}
	if err := s.postCommit(ctx, conversationID, rolesFromMembers); err != nil {
		return err
	}
	return nil
}

func (s *ConversationService) TransferGroupOwner(ctx context.Context, conversationID int64, actor Actor, target Target) (orm.Conversation, error) {
	conv, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return orm.Conversation{}, err
	}
	if conv.ConversationType != ConversationTypeGroup {
		return orm.Conversation{}, ErrNotGroupConversation
	}
	if err := s.requireAct(ctx, conversationID, int64(actor), rbac.ActionGroupOwn); err != nil {
		return orm.Conversation{}, err
	}
	if int64(target) == int64(actor) {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "new owner must be a different member")
	}
	targetRole, err := s.memberRole(ctx, conversationID, int64(target))
	if err != nil {
		return orm.Conversation{}, err
	}
	if targetRole == sharedconversation.RoleOwner {
		return orm.Conversation{}, ErrOwnerTarget
	}
	if targetRole != sharedconversation.RoleMember && targetRole != sharedconversation.RoleAdmin {
		return orm.Conversation{}, ErrNotMember
	}

	isBot, err := s.isBot(ctx, int64(target))
	if err != nil {
		return orm.Conversation{}, err
	}
	if isBot {
		return orm.Conversation{}, errorx.NewCodeError(errorx.CodeBadInput, "bot cannot be group owner")
	}

	err = s.withStore(ctx, func(store ConversationStore) error {
		if rows, err := store.UpdateConversationMemberRole(ctx, conversationID, int64(actor), sharedconversation.RoleAdmin); err != nil {
			return err
		} else if rows == 0 {
			return ErrNotMember
		}
		if rows, err := store.UpdateConversationMemberRole(ctx, conversationID, int64(target), sharedconversation.RoleOwner); err != nil {
			return err
		} else if rows == 0 {
			return ErrNotMember
		}
		return store.UpdateConversationCreator(ctx, conversationID, int64(target))
	})
	if err != nil {
		return orm.Conversation{}, err
	}
	if err := s.postCommit(ctx, conversationID, rolesFromMembers); err != nil {
		return orm.Conversation{}, err
	}

	return s.GetConversationByID(ctx, conversationID)
}

func (s *ConversationService) GetConversationMembersDetail(ctx context.Context, conversationID int64) ([]MemberDetail, error) {
	_, err := s.GetConversationByID(ctx, conversationID)
	if err != nil {
		return nil, err
	}

	rows, err := s.store.GetConversationMembersDetail(ctx, conversationID)
	if err != nil {
		return nil, err
	}

	details := make([]MemberDetail, len(rows))
	for i, r := range rows {
		details[i] = MemberDetail{
			UserID:   r.UserID,
			Email:    r.Email,
			Avatar:   r.Avatar,
			Name:     r.Name,
			Role:     r.Role,
			JoinedAt: r.JoinedAt.UnixMilli(),
		}
	}

	return details, nil
}

func (s *ConversationService) UpdateReadReceipt(ctx context.Context, conversationID int64, actor Actor, lastReadMessageID int64) (ReadState, error) {
	if conversationID <= 0 {
		return ReadState{}, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id is required and must be positive")
	}
	if actor <= 0 {
		return ReadState{}, errorx.NewCodeError(errorx.CodeBadInput, "user_id is required and must be positive")
	}
	if lastReadMessageID <= 0 {
		return ReadState{}, errorx.NewCodeError(errorx.CodeBadInput, "last_read_message_id is required and must be positive")
	}

	if _, err := s.GetConversationByID(ctx, conversationID); err != nil {
		return ReadState{}, err
	}

	isMember, err := s.IsMember(ctx, conversationID, int64(actor))
	if err != nil {
		return ReadState{}, err
	}
	if !isMember {
		return ReadState{}, ErrNotMember
	}

	row, err := s.store.UpsertConversationReadState(ctx, conversationID, int64(actor), lastReadMessageID)
	if err != nil {
		return ReadState{}, err
	}

	return ReadState{
		ConversationID:    row.ConversationID,
		UserID:            row.UserID,
		LastReadMessageID: row.LastReadMessageID,
		UpdatedAt:         row.UpdatedAt.UnixMilli(),
	}, nil
}

func (s *ConversationService) ListConversationReadStates(ctx context.Context, conversationID int64) ([]ReadState, error) {
	if conversationID <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "conversation_id is required and must be positive")
	}

	if _, err := s.GetConversationByID(ctx, conversationID); err != nil {
		return nil, err
	}

	rows, err := s.store.ListConversationReadStates(ctx, conversationID)
	if err != nil {
		return nil, err
	}

	states := make([]ReadState, len(rows))
	for i, r := range rows {
		states[i] = ReadState{
			ConversationID:    r.ConversationID,
			UserID:            r.UserID,
			LastReadMessageID: r.LastReadMessageID,
			UpdatedAt:         r.UpdatedAt.UnixMilli(),
		}
	}

	return states, nil
}
