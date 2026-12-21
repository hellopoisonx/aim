package push

import (
	"context"
	"errors"
	"testing"

	"github.com/hellopoisonx/aim/app/core/rpc/internal/cache"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/config"
	"github.com/hellopoisonx/aim/app/core/rpc/internal/svc"
	"github.com/stretchr/testify/require"
)

func TestPositiveUniqueIDsDropsDuplicatesAndNonPositive(t *testing.T) {
	require.Equal(t, []int64{3, 1}, PositiveUniqueIDs([]int64{3, 0, -1, 1, 3}))
	require.Empty(t, PositiveUniqueIDs(nil))
}

func TestToMemberNodesSkipsSenderAndOriginNode(t *testing.T) {
	svcCtx := &svc.ServiceContext{PresenceStore: fakePresenceDirectory{nodes: []string{"node-a", "node-b"}}}

	calls := make(map[int64][]string)
	err := ToMemberNodes(t.Context(), svcCtx, []int64{42, 43}, 42, "node-b", func(memberID int64, nodeID string) error {
		calls[memberID] = append(calls[memberID], nodeID)
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, calls[42], "sender is skipped")
	require.Equal(t, []string{"node-a"}, calls[43], "origin node is skipped")
}

func TestWriteFanout(t *testing.T) {
	require.True(t, WriteFanout("direct", 2, 50), "direct conversations always write fan out")
	require.True(t, WriteFanout("direct", 100, 1), "the group threshold never applies to direct conversations")
	require.True(t, WriteFanout("group", 49, 50), "a group below the threshold writes fan out")
	require.False(t, WriteFanout("group", 50, 50), "a group at the threshold gets a cursor push")
	require.False(t, WriteFanout("group", 51, 50))
	require.True(t, WriteFanout("group", 49, 0), "a zero threshold falls back to the default of 50")
	require.False(t, WriteFanout("group", 50, 0))
	require.True(t, WriteFanout("group", 49, -1), "a negative threshold falls back to the default of 50")
	require.Equal(t, 50, DefaultGroupFanoutThreshold)
}

type fakeFocusDirectory struct {
	mode           cache.FocusFanoutMode
	activeFocus    int
	err            error
	calls          int
	messageID      int64
	conversationID int64
	threshold      int
}

func (f *fakeFocusDirectory) ResolveGroupFanout(_ context.Context, messageID, conversationID int64, focusThreshold int) (cache.FocusFanoutMode, int, error) {
	f.calls++
	f.messageID = messageID
	f.conversationID = conversationID
	f.threshold = focusThreshold
	return f.mode, f.activeFocus, f.err
}

func TestDecideFanoutUsesActiveFocusCount(t *testing.T) {
	dir := &fakeFocusDirectory{mode: cache.FocusFanoutCursor, activeFocus: 57}
	svcCtx := &svc.ServiceContext{
		Config:         config.Config{FocusFanoutThreshold: 50, GroupFanoutThreshold: 50},
		FocusDirectory: dir,
	}

	decision := DecideFanout(context.Background(), svcCtx, 501, 900, "group", 200)
	require.False(t, decision.WriteFanout)
	require.True(t, decision.FocusKnown)
	require.Equal(t, 57, decision.ActiveFocus)
	require.Equal(t, 50, decision.Threshold)
	require.Equal(t, int64(501), dir.messageID)
	require.Equal(t, int64(900), dir.conversationID)
	require.Equal(t, 50, dir.threshold)

	dir.mode = cache.FocusFanoutWrite
	dir.activeFocus = 3
	decision = DecideFanout(context.Background(), svcCtx, 502, 900, "group", 200)
	require.True(t, decision.WriteFanout, "a huge group with few focused devices writes fan out")
	require.True(t, decision.FocusKnown)
	require.Equal(t, 3, decision.ActiveFocus)
}

func TestDecideFanoutDirectConversationSkipsFocusLookup(t *testing.T) {
	dir := &fakeFocusDirectory{mode: cache.FocusFanoutCursor}
	svcCtx := &svc.ServiceContext{Config: config.Config{FocusFanoutThreshold: 50}, FocusDirectory: dir}

	decision := DecideFanout(context.Background(), svcCtx, 501, 900, "direct", 2)
	require.True(t, decision.WriteFanout)
	require.False(t, decision.FocusKnown)
	require.Zero(t, dir.calls)
}

func TestDecideFanoutFallsBackToMemberCount(t *testing.T) {
	dir := &fakeFocusDirectory{err: errors.New("redis unavailable")}
	svcCtx := &svc.ServiceContext{Config: config.Config{GroupFanoutThreshold: 50}, FocusDirectory: dir}
	require.True(t, DecideFanout(context.Background(), svcCtx, 501, 900, "group", 10).WriteFanout)
	require.False(t, DecideFanout(context.Background(), svcCtx, 502, 900, "group", 50).WriteFanout)

	noDir := &svc.ServiceContext{Config: config.Config{GroupFanoutThreshold: 50}}
	require.False(t, DecideFanout(context.Background(), noDir, 503, 900, "group", 100).WriteFanout)
	require.Equal(t, 50, DefaultFocusFanoutThreshold)
}

func TestDecideFanoutDefaultFocusThreshold(t *testing.T) {
	dir := &fakeFocusDirectory{mode: cache.FocusFanoutWrite}
	svcCtx := &svc.ServiceContext{FocusDirectory: dir}

	_ = DecideFanout(context.Background(), svcCtx, 501, 900, "group", 10)
	require.Equal(t, DefaultFocusFanoutThreshold, dir.threshold)
}
