package push

import (
	"context"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	"github.com/stretchr/testify/require"
)

type fakeOnlineDirectory struct {
	online map[int64]bool
	nodes  map[int64][]string
	err    error
}

func (f fakeOnlineDirectory) SetUserOnline(context.Context, int64, string, string) error {
	return nil
}

func (f fakeOnlineDirectory) GetUserGatewayNodes(_ context.Context, userID int64) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.nodes[userID], nil
}

func (f fakeOnlineDirectory) IsUserOnline(_ context.Context, userID int64) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.online[userID], nil
}

func TestPartitionMembersGroupsOnlineByNodeAndCollectsOffline(t *testing.T) {
	svcCtx := &svc.ServiceContext{PresenceStore: fakeOnlineDirectory{
		online: map[int64]bool{1: true, 2: true, 3: false},
		nodes: map[int64][]string{
			1: {"node-a"},
			2: {"node-a", "node-b"},
			3: {"node-a"},
		},
	}}

	byNode, offline, err := PartitionMembers(context.Background(), svcCtx, []int64{1, 2, 3, 3})
	require.NoError(t, err)
	require.Equal(t, map[string][]int64{
		"node-a": {1, 2},
		"node-b": {2},
	}, byNode)
	require.Equal(t, []int64{3}, offline)
}

func TestPartitionMembersFallsBackToDefaultNodeWithoutPresence(t *testing.T) {
	svcCtx := &svc.ServiceContext{}

	byNode, offline, err := PartitionMembers(context.Background(), svcCtx, []int64{1, 2})
	require.NoError(t, err)
	require.Equal(t, map[string][]int64{"": {1, 2}}, byNode)
	require.Empty(t, offline)
}

func TestPartitionMembersReturnsPresenceError(t *testing.T) {
	svcCtx := &svc.ServiceContext{PresenceStore: fakeOnlineDirectory{err: errors.New("redis down")}}

	_, _, err := PartitionMembers(context.Background(), svcCtx, []int64{1})
	require.Error(t, err)
}

func TestSortedNodeIDs(t *testing.T) {
	require.Equal(t, []string{"node-a", "node-b"}, SortedNodeIDs(map[string][]int64{
		"node-b": {2},
		"node-a": {1},
	}))
}
