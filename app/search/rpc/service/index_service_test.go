package service

import (
	"context"
	"testing"
	"time"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	searchorm "github.com/hellopoisonx/aim/app/search/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

type fakeIndexWriter struct {
	upserts    []searchorm.SearchDocument
	tokens     []string
	applied    bool
	inserted   []searchorm.SearchDocument
	insertToks []string
	deletes    []fakeDelete
	visibility []fakeVisibility
}

type fakeDelete struct {
	sourceType, sourceID string
	updatedAt            time.Time
	eventID              int64
}

type fakeVisibility struct {
	conversationID int64
	visible        []int64
}

func (f *fakeIndexWriter) UpsertVersioned(_ context.Context, doc searchorm.SearchDocument, tokens string) (bool, error) {
	f.upserts = append(f.upserts, doc)
	f.tokens = append(f.tokens, tokens)
	return f.applied, nil
}

func (f *fakeIndexWriter) InsertIgnore(_ context.Context, doc searchorm.SearchDocument, tokens string) error {
	f.inserted = append(f.inserted, doc)
	f.insertToks = append(f.insertToks, tokens)
	return nil
}

func (f *fakeIndexWriter) DeleteVersioned(_ context.Context, sourceType, sourceID string, updatedAt time.Time, eventID int64) error {
	f.deletes = append(f.deletes, fakeDelete{sourceType: sourceType, sourceID: sourceID, updatedAt: updatedAt, eventID: eventID})
	return nil
}

func (f *fakeIndexWriter) UpdateConversationMessageVisibility(_ context.Context, conversationID int64, visible []int64) error {
	f.visibility = append(f.visibility, fakeVisibility{conversationID: conversationID, visible: visible})
	return nil
}

type fakeProjectionClient struct {
	resp     *logicpb.GetSearchProjectionResp
	err      error
	gotType  string
	gotID    string
	listResp *logicpb.ListSearchProjectionsResp
	listReq  *logicpb.ListSearchProjectionsReq
}

func (f *fakeProjectionClient) GetSearchProjection(_ context.Context, in *logicpb.GetSearchProjectionReq, _ ...grpc.CallOption) (*logicpb.GetSearchProjectionResp, error) {
	f.gotType = in.GetSourceType()
	f.gotID = in.GetSourceId()
	return f.resp, f.err
}

func (f *fakeProjectionClient) ListSearchProjections(_ context.Context, in *logicpb.ListSearchProjectionsReq, _ ...grpc.CallOption) (*logicpb.ListSearchProjectionsResp, error) {
	f.listReq = in
	return f.listResp, f.err
}

func TestIndexProjectionUsesVersionedWriterAndRefreshesConversationPermissions(t *testing.T) {
	t.Parallel()
	writer := &fakeIndexWriter{applied: true}
	svc := NewIndexService(writer, NewTextCleaner(), nil)

	err := svc.IndexProjection(context.Background(), &logicpb.SearchProjection{
		SourceType:      "conversation",
		SourceId:        "7",
		ConversationId:  7,
		VisibleUserIds:  []int64{1, 2},
		TextFields:      []string{"研发群"},
		ContentType:     "text",
		SourceCreatedAt: 1000,
		SourceUpdatedAt: 2000,
		LastEventId:     11,
	}, 55)
	require.NoError(t, err)
	require.Len(t, writer.upserts, 1)
	doc := writer.upserts[0]
	require.Equal(t, int64(55), doc.LastEventID, "source change event id is the version tie-breaker")
	require.Equal(t, []int64{1, 2}, []int64(doc.VisibleUserIDs))
	require.False(t, doc.IsDeleted)
	require.Contains(t, writer.tokens[0], "研发")
	require.Len(t, writer.visibility, 1)
	require.Equal(t, int64(7), writer.visibility[0].conversationID)
}

func TestIndexProjectionDoesNotRefreshPermissionsWhenVersionStale(t *testing.T) {
	t.Parallel()
	writer := &fakeIndexWriter{applied: false}
	svc := NewIndexService(writer, NewTextCleaner(), nil)
	err := svc.IndexProjection(context.Background(), &logicpb.SearchProjection{
		SourceType:     "conversation",
		SourceId:       "7",
		ConversationId: 7,
		VisibleUserIds: []int64{2},
		TextFields:     []string{"team"},
		ContentType:    "text",
	}, 1)
	require.NoError(t, err)
	require.Empty(t, writer.visibility)
}

func TestIndexProjectionTombstonesEmptyCleanableSource(t *testing.T) {
	t.Parallel()
	writer := &fakeIndexWriter{applied: true}
	svc := NewIndexService(writer, NewTextCleaner(), nil)
	err := svc.IndexProjection(context.Background(), &logicpb.SearchProjection{
		SourceType:      "message",
		SourceId:        "9",
		ConversationId:  1,
		MessageId:       9,
		TextFields:      []string{`"..."`},
		ContentType:     "text",
		SourceUpdatedAt: 5000,
	}, 0)
	require.NoError(t, err)
	require.Len(t, writer.upserts, 1)
	require.True(t, writer.upserts[0].IsDeleted)
	require.Empty(t, writer.tokens[0])
}

func TestIndexProjectionKeepsEmptyFriendRelations(t *testing.T) {
	t.Parallel()
	writer := &fakeIndexWriter{applied: true}
	svc := NewIndexService(writer, NewTextCleaner(), nil)
	err := svc.IndexProjection(context.Background(), &logicpb.SearchProjection{
		SourceType: "friend", SourceId: "1:2", UserId: 1, FriendId: 2,
		VisibleUserIds: []int64{1}, ContentType: "tags",
	}, 3)
	require.NoError(t, err)
	require.False(t, writer.upserts[0].IsDeleted)
	require.Equal(t, int64(3), writer.upserts[0].LastEventID)
}

func TestBackfillProjectionUsesInsertIgnore(t *testing.T) {
	t.Parallel()
	writer := &fakeIndexWriter{}
	svc := NewIndexService(writer, NewTextCleaner(), nil)
	err := svc.BackfillProjection(context.Background(), &logicpb.SearchProjection{
		SourceType: "user", SourceId: "1", UserId: 1, IsPublic: true,
		ContentType: "text", TextFields: []string{"Alice"},
	})
	require.NoError(t, err)
	require.Len(t, writer.inserted, 1)
	require.Empty(t, writer.upserts)
	require.Contains(t, writer.insertToks[0], "alice")
}

func TestDeleteSourceWritesVersionedTombstone(t *testing.T) {
	t.Parallel()
	writer := &fakeIndexWriter{}
	svc := NewIndexService(writer, NewTextCleaner(), nil)
	require.NoError(t, svc.DeleteSource(context.Background(), "friend", "1:2", 1234, 77))
	require.Len(t, writer.deletes, 1)
	require.Equal(t, int64(77), writer.deletes[0].eventID)
	require.Equal(t, time.UnixMilli(1234).UTC(), writer.deletes[0].updatedAt)

	err := svc.DeleteSource(context.Background(), "bogus", "x", 1, 2)
	var codeErr *errorx.CodeError
	require.ErrorAs(t, err, &codeErr)
	require.Equal(t, errorx.CodeBadInput, codeErr.Code)
}

func TestRefreshProjectionPropagatesNotFoundForRetry(t *testing.T) {
	t.Parallel()
	client := &fakeProjectionClient{err: errorx.NewCodeError(errorx.CodeNotFound, "not found")}
	svc := NewIndexService(&fakeIndexWriter{}, NewTextCleaner(), client)
	err := svc.RefreshProjection(context.Background(), "user", "7", 0)
	require.Error(t, err)
	require.False(t, IsPermanentError(err), "NotFound must retry instead of deleting")
}

func TestIsPermanentError(t *testing.T) {
	t.Parallel()
	require.True(t, IsPermanentError(errorx.NewCodeError(errorx.CodeBadInput, "bad")))
	require.False(t, IsPermanentError(errorx.NewCodeError(errorx.CodeNotFound, "not found")))
	require.False(t, IsPermanentError(errorx.NewCodeError(errorx.CodeInternal, "internal error")))
}
