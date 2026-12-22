package mqs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/search/rpc/internal/svc"
	"github.com/hellopoisonx/aim/app/search/rpc/model/orm"
	searchservice "github.com/hellopoisonx/aim/app/search/rpc/service"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/events"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

func newConsumerSvc(projection *fakeProjection, writer *recordingIndexWriter) *svc.ServiceContext {
	indexer := searchservice.NewIndexService(writer, searchservice.NewTextCleaner(), projection)
	return &svc.ServiceContext{IndexService: indexer}
}

type fakeProjection struct {
	resp     *logicpb.GetSearchProjectionResp
	err      error
	lastType string
	lastID   string
}

func (f *fakeProjection) GetSearchProjection(_ context.Context, in *logicpb.GetSearchProjectionReq, _ ...grpc.CallOption) (*logicpb.GetSearchProjectionResp, error) {
	f.lastType = in.GetSourceType()
	f.lastID = in.GetSourceId()
	return f.resp, f.err
}

func (f *fakeProjection) ListSearchProjections(context.Context, *logicpb.ListSearchProjectionsReq, ...grpc.CallOption) (*logicpb.ListSearchProjectionsResp, error) {
	return &logicpb.ListSearchProjectionsResp{}, nil
}

type recordingIndexWriter struct {
	upsertedSource []string
	versions       []int64
	deletes        []string
	visibility     int
}

func (w *recordingIndexWriter) UpsertVersioned(_ context.Context, doc orm.SearchDocument, _ string) (bool, error) {
	w.upsertedSource = append(w.upsertedSource, doc.SourceType+":"+doc.SourceID)
	w.versions = append(w.versions, doc.LastEventID)
	return true, nil
}

func (w *recordingIndexWriter) InsertIgnore(context.Context, orm.SearchDocument, string) error {
	return nil
}

func (w *recordingIndexWriter) DeleteVersioned(_ context.Context, sourceType, sourceID string, _ time.Time, eventID int64) error {
	w.deletes = append(w.deletes, sourceType+":"+sourceID)
	w.versions = append(w.versions, eventID)
	return nil
}

func (w *recordingIndexWriter) UpdateConversationMessageVisibility(context.Context, int64, []int64) error {
	w.visibility++
	return nil
}

func TestMessageConsumerIndexesProjectedMessageWithMessageIDVersion(t *testing.T) {
	projection := &fakeProjection{resp: &logicpb.GetSearchProjectionResp{Projection: &logicpb.SearchProjection{
		SourceType: "message", SourceId: "99", MessageId: 99, ConversationId: 7,
		VisibleUserIds: []int64{1}, ContentType: "text", TextFields: []string{"hello"},
		SourceCreatedAt: 100, SourceUpdatedAt: 100, LastEventId: 99,
	}}}
	writer := &recordingIndexWriter{}
	svcCtx := newConsumerSvc(projection, writer)
	payload, _ := json.Marshal(events.TransferEvent{MessageID: 99, ConversationID: 7})
	require.NoError(t, NewMessageConsumer(context.Background(), svcCtx).Consume(context.Background(), "7", string(payload)))
	require.Equal(t, "message", projection.lastType)
	require.Equal(t, "99", projection.lastID)
	require.Equal(t, []string{"message:99"}, writer.upsertedSource)
	require.Equal(t, []int64{99}, writer.versions)
}

func TestMessageConsumerRetriesNotFoundButDropsInvalidPayload(t *testing.T) {
	projection := &fakeProjection{err: errorx.NewCodeError(errorx.CodeNotFound, "not found")}
	writer := &recordingIndexWriter{}
	svcCtx := newConsumerSvc(projection, writer)
	payload, _ := json.Marshal(events.TransferEvent{MessageID: 5, ConversationID: 7})
	require.Error(t, NewMessageConsumer(context.Background(), svcCtx).Consume(context.Background(), "7", string(payload)))

	require.NoError(t, NewMessageConsumer(context.Background(), svcCtx).Consume(context.Background(), "7", "{bad"))
	require.NoError(t, NewMessageConsumer(context.Background(), svcCtx).Consume(context.Background(), "7", `{"message_id":0}`))
	require.Empty(t, writer.upsertedSource)
}

func TestSystemMessageConsumerIgnoresNonSystemEvents(t *testing.T) {
	projection := &fakeProjection{}
	svcCtx := newConsumerSvc(projection, &recordingIndexWriter{})
	payload, _ := json.Marshal(events.TransferEvent{MessageID: 5, ConversationID: 7, IsSystem: false})
	require.NoError(t, NewSystemMessageConsumer(context.Background(), svcCtx).Consume(context.Background(), "7", string(payload)))
	require.Empty(t, projection.lastType)
}

func TestUserConsumerUsesUserProjection(t *testing.T) {
	projection := &fakeProjection{resp: &logicpb.GetSearchProjectionResp{Projection: &logicpb.SearchProjection{
		SourceType: "user", SourceId: "42", UserId: 42, IsPublic: true,
		ContentType: "text", TextFields: []string{"alice"},
	}}}
	writer := &recordingIndexWriter{}
	svcCtx := newConsumerSvc(projection, writer)
	payload, _ := json.Marshal(events.UserCreatedEvent{UserID: 42})
	require.NoError(t, NewUserConsumer(context.Background(), svcCtx).Consume(context.Background(), "42", string(payload)))
	require.Equal(t, "42", projection.lastID)
	require.Equal(t, []string{"user:42"}, writer.upsertedSource)
}

func TestFriendApplicationConsumerUsesExplicitDirection(t *testing.T) {
	projection := &fakeProjection{resp: &logicpb.GetSearchProjectionResp{Projection: &logicpb.SearchProjection{
		SourceType: "friend_application", SourceId: "1:2", UserId: 1, FriendId: 2,
		VisibleUserIds: []int64{1, 2}, ContentType: "relation",
	}}}
	writer := &recordingIndexWriter{}
	svcCtx := newConsumerSvc(projection, writer)
	payload, _ := json.Marshal(events.FriendApplicationEvent{
		TargetUserID: 2, UserID: 2, FriendID: 1, Status: "accepted",
		RequesterUserID: 1, RecipientUserID: 2, ActorID: 2,
	})
	require.NoError(t, NewFriendApplicationConsumer(context.Background(), svcCtx).Consume(context.Background(), "2", string(payload)))
	require.Equal(t, "1:2", projection.lastID)
	require.Equal(t, []string{"friend_application:1:2"}, writer.upsertedSource)
}

func TestSourceChangeConsumerDeleteWritesTombstoneDirectly(t *testing.T) {
	projection := &fakeProjection{}
	writer := &recordingIndexWriter{}
	svcCtx := newConsumerSvc(projection, writer)
	payload, _ := json.Marshal(events.SearchSourceChangedEvent{
		EventID: 88, Op: events.SearchOpDelete, SourceType: "friend_application",
		SourceID: "1:2", OccurredAt: 1000,
	})
	require.NoError(t, NewSourceChangeConsumer(context.Background(), svcCtx).Consume(context.Background(), "1:2", string(payload)))
	require.Equal(t, []string{"friend_application:1:2"}, writer.deletes)
	require.Equal(t, []int64{88}, writer.versions)
	require.Empty(t, projection.lastType)
}

func TestSourceChangeConsumerUpsertUsesEventIDVersion(t *testing.T) {
	projection := &fakeProjection{resp: &logicpb.GetSearchProjectionResp{Projection: &logicpb.SearchProjection{
		SourceType: "user", SourceId: "1", UserId: 1, IsPublic: true,
		ContentType: "text", TextFields: []string{"alice"},
	}}}
	writer := &recordingIndexWriter{}
	svcCtx := newConsumerSvc(projection, writer)
	payload, _ := json.Marshal(events.SearchSourceChangedEvent{
		EventID: 777, Op: events.SearchOpUpsert, SourceType: "user", SourceID: "1",
	})
	require.NoError(t, NewSourceChangeConsumer(context.Background(), svcCtx).Consume(context.Background(), "1", string(payload)))
	require.Equal(t, []string{"user:1"}, writer.upsertedSource)
	require.Equal(t, []int64{777}, writer.versions)
}

func TestSourceChangeConsumerDropsInvalidEvents(t *testing.T) {
	projection := &fakeProjection{}
	writer := &recordingIndexWriter{}
	svcCtx := newConsumerSvc(projection, writer)
	consumer := NewSourceChangeConsumer(context.Background(), svcCtx)
	for _, payload := range []string{
		"{bad",
		`{"event_id":1,"op":"unknown","source_type":"user","source_id":"1"}`,
		`{"event_id":1,"op":"upsert","source_type":"bogus","source_id":"1"}`,
		`{"event_id":0,"op":"delete","source_type":"user","source_id":"1"}`,
	} {
		require.NoError(t, consumer.Consume(context.Background(), "k", payload))
	}
	require.Empty(t, writer.upsertedSource)
	require.Empty(t, writer.deletes)
}
