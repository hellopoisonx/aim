package service

import (
	"context"
	"errors"
	"strconv"
	"time"

	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	searchorm "github.com/hellopoisonx/aim/app/search/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/hellopoisonx/aim/app/shared/events"
	"google.golang.org/grpc"
)

// IndexWriter is the DAO slice used by IndexService.
type IndexWriter interface {
	UpsertVersioned(ctx context.Context, doc searchorm.SearchDocument, tokens string) (bool, error)
	InsertIgnore(ctx context.Context, doc searchorm.SearchDocument, tokens string) error
	DeleteVersioned(ctx context.Context, sourceType, sourceID string, updatedAt time.Time, eventID int64) error
	UpdateConversationMessageVisibility(ctx context.Context, conversationID int64, visible []int64) error
}

// ProjectionClient is the logic SearchProjectionService client slice.
type ProjectionClient interface {
	GetSearchProjection(ctx context.Context, in *logicpb.GetSearchProjectionReq, opts ...grpc.CallOption) (*logicpb.GetSearchProjectionResp, error)
	ListSearchProjections(ctx context.Context, in *logicpb.ListSearchProjectionsReq, opts ...grpc.CallOption) (*logicpb.ListSearchProjectionsResp, error)
}

// IndexService turns logic projections into search_documents rows. It never
// persists body text: the cleaner's token string exists only as the tsvector
// expression argument.
type IndexService struct {
	writer     IndexWriter
	cleaner    *TextCleaner
	projection ProjectionClient
}

func NewIndexService(writer IndexWriter, cleaner *TextCleaner, projection ProjectionClient) *IndexService {
	if cleaner == nil {
		cleaner = NewTextCleaner()
	}
	return &IndexService{writer: writer, cleaner: cleaner, projection: projection}
}

func ValidSourceType(sourceType string) bool {
	switch sourceType {
	case events.SearchSourceUser, events.SearchSourceFriend, events.SearchSourceConversation,
		events.SearchSourceMessage, events.SearchSourceFriendApplication:
		return true
	default:
		return false
	}
}

func msTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Unix(0, 0).UTC()
	}
	return time.UnixMilli(ms).UTC()
}

func (s *IndexService) buildDocument(p *logicpb.SearchProjection) (searchorm.SearchDocument, string) {
	doc := searchorm.SearchDocument{
		SourceType:      p.GetSourceType(),
		SourceID:        p.GetSourceId(),
		UserID:          p.GetUserId(),
		FriendID:        p.GetFriendId(),
		ConversationID:  p.GetConversationId(),
		MessageID:       p.GetMessageId(),
		VisibleUserIDs:  p.GetVisibleUserIds(),
		IsPublic:        p.GetIsPublic(),
		SourceCreatedAt: msTime(p.GetSourceCreatedAt()),
		SourceUpdatedAt: msTime(p.GetSourceUpdatedAt()),
		LastEventID:     p.GetLastEventId(),
		IsDeleted:       p.GetDeleted(),
	}
	tokens := s.cleaner.Clean(p.GetContentType(), p.GetTextFields())
	if !doc.IsDeleted && tokens == "" && doc.SourceType != events.SearchSourceFriend && doc.SourceType != events.SearchSourceFriendApplication {
		doc.IsDeleted = true
	}
	if doc.IsDeleted {
		doc.SearchVector = nil
		deletedAt := doc.SourceUpdatedAt
		doc.DeletedAt = &deletedAt
		return doc, ""
	}
	return doc, tokens
}

// IndexProjection writes one projection using versioned upsert semantics.
func (s *IndexService) IndexProjection(ctx context.Context, p *logicpb.SearchProjection, overrideLastEventID int64) error {
	if s == nil || s.writer == nil {
		return errors.New("search index service is not configured")
	}
	if p == nil {
		return errorx.NewCodeError(errorx.CodeBadInput, "empty search projection")
	}
	if !ValidSourceType(p.GetSourceType()) || p.GetSourceId() == "" {
		return errorx.NewCodeError(errorx.CodeBadInput, "invalid search projection source")
	}
	doc, tokens := s.buildDocument(p)
	if overrideLastEventID > 0 {
		doc.LastEventID = overrideLastEventID
	}
	applied, err := s.writer.UpsertVersioned(ctx, doc, tokens)
	if err != nil {
		return err
	}
	if applied && !doc.IsDeleted && doc.SourceType == events.SearchSourceConversation && doc.ConversationID > 0 {
		if err := s.writer.UpdateConversationMessageVisibility(ctx, doc.ConversationID, doc.VisibleUserIDs); err != nil {
			return err
		}
	}
	return nil
}

// BackfillProjection writes a snapshot without overwriting a newer realtime
// document or tombstone.
func (s *IndexService) BackfillProjection(ctx context.Context, p *logicpb.SearchProjection) error {
	if s == nil || s.writer == nil {
		return errors.New("search index service is not configured")
	}
	if p == nil || !ValidSourceType(p.GetSourceType()) || p.GetSourceId() == "" {
		return errorx.NewCodeError(errorx.CodeBadInput, "invalid search projection source")
	}
	doc, tokens := s.buildDocument(p)
	return s.writer.InsertIgnore(ctx, doc, tokens)
}

// DeleteSource writes a versioned tombstone directly (op=delete events).
func (s *IndexService) DeleteSource(ctx context.Context, sourceType, sourceID string, occurredAtMS int64, eventID int64) error {
	if s == nil || s.writer == nil {
		return errors.New("search index service is not configured")
	}
	if !ValidSourceType(sourceType) || sourceID == "" {
		return errorx.NewCodeError(errorx.CodeBadInput, "invalid search delete source")
	}
	return s.writer.DeleteVersioned(ctx, sourceType, sourceID, msTime(occurredAtMS), eventID)
}

// RefreshProjection re-reads the authoritative projection from logic and indexes
// it. NotFound is returned to the caller so the consumer retries; it is never
// interpreted as a deletion.
func (s *IndexService) RefreshProjection(ctx context.Context, sourceType, sourceID string, overrideLastEventID int64) error {
	if s == nil || s.projection == nil {
		return errors.New("search projection client is not configured")
	}
	if !ValidSourceType(sourceType) || sourceID == "" {
		return errorx.NewCodeError(errorx.CodeBadInput, "invalid search projection source")
	}
	resp, err := s.projection.GetSearchProjection(ctx, &logicpb.GetSearchProjectionReq{
		SourceType: sourceType,
		SourceId:   sourceID,
	})
	if err != nil {
		return err
	}
	return s.IndexProjection(ctx, resp.GetProjection(), overrideLastEventID)
}

// IsPermanentError reports whether an upstream projection error is an invalid
// request that redelivery cannot fix. NotFound and infrastructure errors stay
// retryable.
func IsPermanentError(err error) bool {
	if err == nil {
		return false
	}
	codeErr := errorx.FromGRPCError(err)
	if codeErr == nil {
		if direct, ok := errors.AsType[*errorx.CodeError](err); ok {
			codeErr = direct
		}
	}
	if codeErr == nil {
		return false
	}
	return codeErr.Code == errorx.CodeBadInput || codeErr.Code == errorx.CodeConflict
}

// SourceIDForMessage is the stable source key for an archived message trigger.
func SourceIDForMessage(messageID int64) string {
	return strconv.FormatInt(messageID, 10)
}
