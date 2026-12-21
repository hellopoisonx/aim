package service

import (
	"context"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/logic/rpc/internal/service/rbac"
	"github.com/hellopoisonx/aim/app/logic/rpc/internal/servicefakes"
	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
	shareduser "github.com/hellopoisonx/aim/app/shared/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingConversationStore struct {
	*servicefakes.ConversationStore
	batchAddCalls       int
	singleAddCalls      int
	batchUserTypeCalls  int
	singleUserTypeCalls int
	lastUserTypeCount   int
}

func (s *countingConversationStore) AddConversationMembersBatch(ctx context.Context, conversationID int64, members []orm.ConversationMember) (int64, error) {
	s.batchAddCalls++
	return s.ConversationStore.AddConversationMembersBatch(ctx, conversationID, members)
}

func (s *countingConversationStore) AddConversationMemberWithRole(ctx context.Context, conversationID, userID int64, role sharedconversation.Role) (int64, error) {
	s.singleAddCalls++
	return s.ConversationStore.AddConversationMemberWithRole(ctx, conversationID, userID, role)
}

func (s *countingConversationStore) GetUserTypes(ctx context.Context, ids []int64) (map[int64]string, error) {
	s.batchUserTypeCalls++
	s.lastUserTypeCount = len(ids)
	return s.ConversationStore.GetUserTypes(ctx, ids)
}

func (s *countingConversationStore) GetUserType(ctx context.Context, id int64) (string, error) {
	s.singleUserTypeCalls++
	return s.ConversationStore.GetUserType(ctx, id)
}

type countingTxRunner struct {
	store ConversationStore
	calls int
}

func (r *countingTxRunner) WithTx(_ context.Context, fn func(tx ConversationStore) error) error {
	r.calls++
	return fn(r.store)
}

func memberIDsFrom(start, count int64) []int64 {
	ids := make([]int64, 0, count)
	for id := start; id < start+count; id++ {
		ids = append(ids, id)
	}
	return ids
}

func TestConversationService_CreateConversation_LargeGroupBatchesWritesAndRoles(t *testing.T) {
	ctx := context.Background()
	counts := &countingConversationStore{ConversationStore: servicefakes.NewConversationStore()}
	authz, err := rbac.New(nil)
	require.NoError(t, err)
	runner := &countingTxRunner{store: counts}
	svc := NewConversationService(counts, authz, testSnowflake, runner)

	memberIDs := memberIDsFrom(1, 200)
	conv, err := svc.CreateConversation(ctx, sharedconversation.TypeGroup, 1, memberIDs, "large", "")
	require.NoError(t, err)

	assert.Equal(t, 1, runner.calls, "conversation and members must be written in one transaction")
	assert.Equal(t, 1, counts.batchAddCalls, "members must be inserted in one batch")
	assert.Zero(t, counts.singleAddCalls, "no per-member insert is allowed")
	assert.Equal(t, 1, counts.batchUserTypeCalls, "user types must be resolved in one query")
	assert.Zero(t, counts.singleUserTypeCalls, "no per-member user type query is allowed")
	assert.Equal(t, 200, counts.lastUserTypeCount)
	assert.Len(t, counts.Members[conv.ID], 200)

	ownerRole, err := authz.HasRole(ctx, "user:1", rbac.Domain(conv.ID), sharedconversation.RoleOwner)
	require.NoError(t, err)
	assert.True(t, ownerRole)
	lastMember := mustSubject(t, shareduser.TypeHuman, 200)
	memberRole, err := authz.HasRole(ctx, lastMember, rbac.Domain(conv.ID), sharedconversation.RoleMember)
	require.NoError(t, err)
	assert.True(t, memberRole)
}

func TestConversationService_AddGroupMembers_LargeBatchBatchesWritesAndRoles(t *testing.T) {
	ctx := context.Background()
	counts := &countingConversationStore{ConversationStore: servicefakes.NewConversationStore()}
	authz, err := rbac.New(nil)
	require.NoError(t, err)
	runner := &countingTxRunner{store: counts}
	svc := NewConversationService(counts, authz, testSnowflake, runner)

	conv, err := svc.CreateConversation(ctx, sharedconversation.TypeGroup, 1, []int64{1, 2, 3}, "group", "")
	require.NoError(t, err)

	counts.batchAddCalls = 0
	counts.singleAddCalls = 0
	counts.batchUserTypeCalls = 0

	newIDs := memberIDsFrom(100, 200)
	_, err = svc.AddGroupMembers(ctx, conv.ID, 1, newIDs)
	require.NoError(t, err)

	assert.Equal(t, 1, counts.batchAddCalls, "new members must be inserted in one batch")
	assert.Zero(t, counts.singleAddCalls, "no per-member insert is allowed")
	assert.Equal(t, 1, counts.batchUserTypeCalls, "all roles must be rebuilt from one user type query")
	assert.Equal(t, 203, counts.lastUserTypeCount)
	assert.Len(t, counts.Members[conv.ID], 203)

	newMember := mustSubject(t, shareduser.TypeHuman, 299)
	memberRole, err := authz.HasRole(ctx, newMember, rbac.Domain(conv.ID), sharedconversation.RoleMember)
	require.NoError(t, err)
	assert.True(t, memberRole)
}

func TestConversationService_RemoveGroupMembers_LargeBatchRebuildsRolesOnce(t *testing.T) {
	ctx := context.Background()
	counts := &countingConversationStore{ConversationStore: servicefakes.NewConversationStore()}
	authz, err := rbac.New(nil)
	require.NoError(t, err)
	runner := &countingTxRunner{store: counts}
	svc := NewConversationService(counts, authz, testSnowflake, runner)

	allIDs := memberIDsFrom(1, 200)
	conv, err := svc.CreateConversation(ctx, sharedconversation.TypeGroup, 1, allIDs, "group", "")
	require.NoError(t, err)

	counts.batchUserTypeCalls = 0
	removeIDs := memberIDsFrom(101, 100)
	require.NoError(t, svc.RemoveGroupMembers(ctx, conv.ID, 1, removeIDs))

	assert.Equal(t, 1, counts.batchUserTypeCalls, "role rebuild must batch user type lookup")
	assert.Equal(t, 100, counts.lastUserTypeCount)
	assert.Len(t, counts.Members[conv.ID], 100)

	for _, uid := range removeIDs[:2] {
		removed := mustSubject(t, shareduser.TypeHuman, uid)
		ok, err := authz.HasRole(ctx, removed, rbac.Domain(conv.ID), sharedconversation.RoleMember)
		require.NoError(t, err)
		assert.False(t, ok, "removed member %d still has a role", uid)
	}
	ownerRole, err := authz.HasRole(ctx, "user:1", rbac.Domain(conv.ID), sharedconversation.RoleOwner)
	require.NoError(t, err)
	assert.True(t, ownerRole)

	// Removing a member that is not in the group reports the domain error.
	err = svc.RemoveGroupMembers(ctx, conv.ID, 1, []int64{99999})
	require.ErrorIs(t, err, ErrNotMember)
	assert.Equal(t, "user:99999", mustSubject(t, shareduser.TypeHuman, 99999))
}

func TestConversationService_CreateConversation_RoleSyncFailureRollsBack(t *testing.T) {
	ctx := context.Background()
	base := servicefakes.NewConversationStore()
	counts := &countingConversationStore{ConversationStore: base}
	authz, err := rbac.New(nil)
	require.NoError(t, err)
	failing := replaceFailingAuthorizer{Authorizer: authz, err: errors.New("rbac unavailable")}
	svc := NewConversationService(counts, failing, testSnowflake, &countingTxRunner{store: counts})

	_, err = svc.CreateConversation(ctx, sharedconversation.TypeGroup, 1, memberIDsFrom(1, 200), "large", "")
	require.Error(t, err)
	assert.Empty(t, base.Conversations, "failed role sync must not leave an orphan conversation")
	assert.Empty(t, base.Members, "failed role sync must remove the created members")
}
