package dao

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hellopoisonx/aim/app/search/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
)

// SearchHitRow is one reference-only search result row.
type SearchHitRow struct {
	ID              int64     `gorm:"column:id"`
	SourceType      string    `gorm:"column:source_type"`
	SourceID        string    `gorm:"column:source_id"`
	UserID          int64     `gorm:"column:user_id"`
	FriendID        int64     `gorm:"column:friend_id"`
	ConversationID  int64     `gorm:"column:conversation_id"`
	MessageID       int64     `gorm:"column:message_id"`
	SourceCreatedAt time.Time `gorm:"column:source_created_at"`
	SourceUpdatedAt time.Time `gorm:"column:source_updated_at"`
}

// SearchQuery is the normalized query passed to the DAO.
type SearchQuery struct {
	CallerUserID    int64
	TokenQuery      string
	SourceTypes     []string
	ConversationID  int64
	CursorCreatedAt int64
	CursorID        int64
	Limit           int
}

const searchDocumentColumns = `
sd.id, sd.source_type, sd.source_id, sd.user_id, sd.friend_id, sd.conversation_id, sd.message_id,
sd.source_created_at, sd.source_updated_at`

// Search runs the permission-filtered full-text query. Permission filtering
// happens in SQL before any scope/order operation.
func (s *Store) Search(ctx context.Context, q SearchQuery) ([]SearchHitRow, error) {
	if len(q.SourceTypes) == 0 {
		return nil, nil
	}

	var b strings.Builder
	args := make([]any, 0, 12+len(q.SourceTypes))
	args = append(args, q.TokenQuery, q.CallerUserID)
	b.WriteString(`WITH q AS (SELECT plainto_tsquery('simple', ?::text) AS query)
SELECT `)
	b.WriteString(searchDocumentColumns)
	b.WriteString(`
FROM search_documents sd, q
WHERE NOT sd.is_deleted
  AND (sd.is_public OR ?::bigint = ANY(sd.visible_user_ids))
  AND sd.source_type IN (`)
	for i, sourceType := range q.SourceTypes {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("?")
		args = append(args, sourceType)
	}
	b.WriteString(`)
  AND (
      sd.search_vector @@ q.query
      OR (sd.source_type = 'friend' AND EXISTS (
          SELECT 1 FROM search_documents u
          WHERE u.source_type = 'user'
            AND u.source_id = sd.friend_id::text
            AND NOT u.is_deleted
            AND u.search_vector @@ q.query
      ))
      OR (sd.source_type = 'friend_application' AND EXISTS (
          SELECT 1 FROM search_documents u
          WHERE u.source_type = 'user'
            AND u.source_id IN (sd.user_id::text, sd.friend_id::text)
            AND NOT u.is_deleted
            AND u.search_vector @@ q.query
      ))
  )`)

	if q.ConversationID > 0 {
		b.WriteString(` AND (sd.source_type <> 'message' OR sd.conversation_id = ?::bigint)`)
		args = append(args, q.ConversationID)
	}
	if q.CursorCreatedAt > 0 {
		b.WriteString(` AND (sd.source_created_at < to_timestamp(?::double precision / 1000.0)
			OR (sd.source_created_at = to_timestamp(?::double precision / 1000.0) AND sd.id < ?))`)
		args = append(args, q.CursorCreatedAt, q.CursorCreatedAt, q.CursorID)
	}
	b.WriteString(` ORDER BY sd.source_created_at DESC, sd.id DESC LIMIT ?`)
	args = append(args, q.Limit)

	var rows []SearchHitRow
	if err := s.db.WithContext(ctx).Raw(b.String(), args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// UpsertVersioned inserts or updates the document only when the incoming
// version is newer. It reports whether the row was written.
func (s *Store) UpsertVersioned(ctx context.Context, doc orm.SearchDocument, tokens string) (bool, error) {
	if doc.VisibleUserIDs == nil {
		doc.VisibleUserIDs = pgtypes.Int64Array{}
	}
	vector := "NULL"
	args := []any{
		doc.SourceType, doc.SourceID, doc.UserID, doc.FriendID, doc.ConversationID, doc.MessageID,
		doc.VisibleUserIDs, doc.IsPublic,
	}
	if tokens != "" && !doc.IsDeleted {
		vector = "to_tsvector('simple', ?)"
		args = append(args, tokens)
	}
	args = append(args,
		doc.SourceCreatedAt, doc.SourceUpdatedAt, doc.IsDeleted, doc.DeletedAt, doc.LastEventID,
	)
	query := `
INSERT INTO search_documents (
    source_type, source_id, user_id, friend_id, conversation_id, message_id,
    visible_user_ids, is_public, search_vector, source_created_at, source_updated_at,
    is_deleted, deleted_at, last_event_id
) VALUES (?, ?, ?, ?, ?, ?, CAST(? AS bigint[]), ?, ` + vector + `, ?, ?, ?, ?, ?)
ON CONFLICT (source_type, source_id) DO UPDATE SET
    user_id = EXCLUDED.user_id,
    friend_id = EXCLUDED.friend_id,
    conversation_id = EXCLUDED.conversation_id,
    message_id = EXCLUDED.message_id,
    visible_user_ids = EXCLUDED.visible_user_ids,
    is_public = EXCLUDED.is_public,
    search_vector = EXCLUDED.search_vector,
    source_created_at = EXCLUDED.source_created_at,
    source_updated_at = EXCLUDED.source_updated_at,
    is_deleted = EXCLUDED.is_deleted,
    deleted_at = EXCLUDED.deleted_at,
    last_event_id = EXCLUDED.last_event_id
WHERE (EXCLUDED.source_updated_at > search_documents.source_updated_at)
   OR (EXCLUDED.source_updated_at = search_documents.source_updated_at
       AND EXCLUDED.last_event_id > search_documents.last_event_id)`
	result := s.db.WithContext(ctx).Exec(query, args...)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// InsertIgnore writes a backfill snapshot without overwriting any real-time
// version or tombstone already present for the source.
func (s *Store) InsertIgnore(ctx context.Context, doc orm.SearchDocument, tokens string) error {
	if doc.VisibleUserIDs == nil {
		doc.VisibleUserIDs = pgtypes.Int64Array{}
	}
	vector := "NULL"
	args := []any{
		doc.SourceType, doc.SourceID, doc.UserID, doc.FriendID, doc.ConversationID, doc.MessageID,
		doc.VisibleUserIDs, doc.IsPublic,
	}
	if tokens != "" && !doc.IsDeleted {
		vector = "to_tsvector('simple', ?)"
		args = append(args, tokens)
	}
	args = append(args, doc.SourceCreatedAt, doc.SourceUpdatedAt, doc.IsDeleted, doc.DeletedAt, doc.LastEventID)
	query := `
INSERT INTO search_documents (
    source_type, source_id, user_id, friend_id, conversation_id, message_id,
    visible_user_ids, is_public, search_vector, source_created_at, source_updated_at,
    is_deleted, deleted_at, last_event_id
) VALUES (?, ?, ?, ?, ?, ?, CAST(? AS bigint[]), ?, ` + vector + `, ?, ?, ?, ?, ?)
ON CONFLICT (source_type, source_id) DO NOTHING`
	return s.db.WithContext(ctx).Exec(query, args...).Error
}

// DeleteVersioned writes a versioned tombstone, inserting one if the source was
// never indexed, so an older event or backfill can never resurrect it.
func (s *Store) DeleteVersioned(ctx context.Context, sourceType, sourceID string, updatedAt time.Time, eventID int64) error {
	const query = `
INSERT INTO search_documents (
    source_type, source_id, source_created_at, source_updated_at,
    is_deleted, deleted_at, last_event_id
) VALUES (?, ?, ?, ?, TRUE, ?, ?)
ON CONFLICT (source_type, source_id) DO UPDATE SET
    is_deleted = TRUE,
    deleted_at = EXCLUDED.deleted_at,
    search_vector = NULL,
    last_event_id = EXCLUDED.last_event_id,
    source_updated_at = EXCLUDED.source_updated_at
WHERE (EXCLUDED.source_updated_at > search_documents.source_updated_at)
   OR (EXCLUDED.source_updated_at = search_documents.source_updated_at
       AND EXCLUDED.last_event_id > search_documents.last_event_id)`
	return s.db.WithContext(ctx).Exec(query, sourceType, sourceID, updatedAt, updatedAt, updatedAt, eventID).Error
}

// UpdateConversationMessageVisibility refreshes permission metadata for every
// message of a conversation. It never changes the message version.
func (s *Store) UpdateConversationMessageVisibility(ctx context.Context, conversationID int64, visible []int64) error {
	const query = `
UPDATE search_documents
SET visible_user_ids = CAST(? AS bigint[])
WHERE source_type = 'message' AND conversation_id = ?`
	if visible == nil {
		visible = []int64{}
	}
	return s.db.WithContext(ctx).Exec(query, pgtypes.Int64Array(visible), conversationID).Error
}

// GetBySource loads one indexed document for diagnostics and tests.
func (s *Store) GetBySource(ctx context.Context, sourceType, sourceID string) (orm.SearchDocument, error) {
	var doc orm.SearchDocument
	if err := s.db.WithContext(ctx).
		Where("source_type = ? AND source_id = ?", sourceType, sourceID).
		First(&doc).Error; err != nil {
		return orm.SearchDocument{}, err
	}
	return doc, nil
}

// CountByType returns indexed (non-deleted) counts per source type.
func (s *Store) CountByType(ctx context.Context) (map[string]int64, error) {
	var rows []struct {
		SourceType string
		Count      int64
	}
	if err := s.db.WithContext(ctx).
		Raw(`SELECT source_type, COUNT(*) AS count FROM search_documents WHERE NOT is_deleted GROUP BY source_type`).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[row.SourceType] = row.Count
	}
	return out, nil
}

// String describes a query for error context without leaking tokens.
func (q SearchQuery) String() string {
	return fmt.Sprintf("search types=%v limit=%d", q.SourceTypes, q.Limit)
}
