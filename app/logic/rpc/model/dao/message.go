package dao

import (
	"context"
	"time"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedconversation "github.com/hellopoisonx/aim/app/shared/conversation"
)

// MessageSearchRow is a message plus search highlighting metadata.
type MessageSearchRow struct {
	orm.Message
	Snippet string
}

// InsertMessage persists an archived message and allocates its per-conversation
// timeline seq. Callers run it inside a transaction so the seq bump and the
// INSERT commit or roll back together. CreatedAt is filled by GORM when the
// caller leaves it zero.
//
// A message whose id already exists returns the seq it was archived with, so a
// broker redelivery never allocates a second seq. The returned conversation type
// lets the archive consumer decide whether to publish a timeline event without
// another query.
func (s *Store) InsertMessage(ctx context.Context, message orm.Message) (int64, string, error) {
	db := s.db.WithContext(ctx)

	if message.ID > 0 {
		var existing struct {
			Seq              int64
			ConversationType string
		}
		err := db.Raw(`SELECT m.seq, c.conversation_type
			FROM messages m
			JOIN conversations c ON c.id = m.conversation_id
			WHERE m.id = ?`, message.ID).Scan(&existing).Error
		if err != nil {
			return 0, "", err
		}
		if existing.Seq > 0 {
			return existing.Seq, existing.ConversationType, nil
		}
	}

	var allocated struct {
		LastSeq          int64
		ConversationType string
	}
	err := db.Raw(`UPDATE conversations SET last_seq = last_seq + 1
		WHERE id = ?
		RETURNING last_seq, conversation_type`, message.ConversationID).Scan(&allocated).Error
	if err != nil {
		return 0, "", err
	}
	if allocated.LastSeq == 0 {
		return 0, "", ErrNotFound
	}

	message.Seq = allocated.LastSeq
	if err := db.Create(&message).Error; err != nil {
		return 0, "", err
	}

	return allocated.LastSeq, allocated.ConversationType, nil
}

// ArchiveMessage inserts a message inside its own transaction so the seq bump
// and the INSERT commit together. It is the archive consumer's entry point;
// callers that already run inside a transaction call InsertMessage on the
// tx-bound store instead.
func (s *Store) ArchiveMessage(ctx context.Context, message orm.Message) (int64, string, error) {
	var (
		seq              int64
		conversationType string
	)

	err := s.WithTx(ctx, func(tx *Store) error {
		var err error
		seq, conversationType, err = tx.InsertMessage(ctx, message)
		return err
	})

	return seq, conversationType, err
}

// ListMessagesAfterSeq lists messages with seq greater than afterSeq, oldest
// first. It backs the forward timeline read behind the large-group cursor push.
func (s *Store) ListMessagesAfterSeq(ctx context.Context, conversationID, afterSeq int64, limit int32) ([]orm.Message, error) {
	var messages []orm.Message
	if err := s.db.WithContext(ctx).
		Where("conversation_id = ? AND seq > ?", conversationID, afterSeq).
		Order("seq ASC").
		Limit(int(limit)).
		Find(&messages).Error; err != nil {
		return nil, err
	}

	return messages, nil
}

// ListMessagesByConversation lists messages older than cursor; the zero cursor
// addresses the newest page.
func (s *Store) ListMessagesByConversation(ctx context.Context, conversationID int64, cursor sharedconversation.MessageCursor, limit int32) ([]orm.Message, error) {
	query := s.db.WithContext(ctx).Where("conversation_id = ?", conversationID)
	if !cursor.IsZero() {
		query = query.Where("created_at < ? OR (created_at = ? AND id < ?)", cursor.CreatedAt, cursor.CreatedAt, cursor.ID)
	}

	var messages []orm.Message
	if err := query.
		Order("created_at DESC, id DESC").
		Limit(int(limit)).
		Find(&messages).Error; err != nil {
		return nil, err
	}

	return messages, nil
}

// CountMessagesByConversation counts all archived messages in a conversation.
func (s *Store) CountMessagesByConversation(ctx context.Context, conversationID int64) (int64, error) {
	var count int64
	if err := s.db.WithContext(ctx).
		Model(&orm.Message{}).
		Where("conversation_id = ?", conversationID).
		Count(&count).Error; err != nil {
		return 0, err
	}

	return count, nil
}

// SearchMessagesGlobal searches messages across all conversations the user
// belongs to, with cursor pagination.
func (s *Store) SearchMessagesGlobal(ctx context.Context, userID int64, search string, cursorCreatedAt *time.Time, cursorID int64, limit int32) ([]MessageSearchRow, error) {
	const query = `
SELECT m.id, m.conversation_id, m.sender_id, m.message_type, m.content, m.client_msg_id, m.mentions, m.created_at,
       ts_headline('simple', m.content #>> '{}', plainto_tsquery('simple', ?),
                   'StartSel=<mark>, StopSel=</mark>, MaxWords=18, MinWords=3, ShortWord=1') AS snippet
FROM messages m
JOIN conversation_members cm ON cm.conversation_id = m.conversation_id AND cm.user_id = ?
WHERE (
        to_tsvector('simple', m.content #>> '{}') @@ plainto_tsquery('simple', ?)
        OR (m.content #>> '{}') ILIKE '%' || ? || '%'
      )
  AND (
        ?::timestamptz IS NULL
        OR m.created_at < ?::timestamptz
        OR (m.created_at = ?::timestamptz AND m.id < ?)
      )
ORDER BY m.created_at DESC, m.id DESC
LIMIT ?`

	var rows []MessageSearchRow
	if err := s.db.WithContext(ctx).Raw(query,
		search, userID, search, search,
		cursorCreatedAt, cursorCreatedAt, cursorCreatedAt, cursorID,
		limit,
	).Scan(&rows).Error; err != nil {
		return nil, err
	}

	return rows, nil
}

// SearchMessagesInConversation searches messages inside one conversation.
func (s *Store) SearchMessagesInConversation(ctx context.Context, userID, conversationID int64, search string, cursorCreatedAt *time.Time, cursorID int64, limit int32) ([]MessageSearchRow, error) {
	const query = `
SELECT m.id, m.conversation_id, m.sender_id, m.message_type, m.content, m.client_msg_id, m.mentions, m.created_at,
       ts_headline('simple', m.content #>> '{}', plainto_tsquery('simple', ?),
                   'StartSel=<mark>, StopSel=</mark>, MaxWords=18, MinWords=3, ShortWord=1') AS snippet
FROM messages m
JOIN conversation_members cm ON cm.conversation_id = m.conversation_id AND cm.user_id = ?
WHERE m.conversation_id = ?
  AND (
        to_tsvector('simple', m.content #>> '{}') @@ plainto_tsquery('simple', ?)
        OR (m.content #>> '{}') ILIKE '%' || ? || '%'
      )
  AND (
        ?::timestamptz IS NULL
        OR m.created_at < ?::timestamptz
        OR (m.created_at = ?::timestamptz AND m.id < ?)
      )
ORDER BY m.created_at DESC, m.id DESC
LIMIT ?`

	var rows []MessageSearchRow
	if err := s.db.WithContext(ctx).Raw(query,
		search, userID, conversationID, search, search,
		cursorCreatedAt, cursorCreatedAt, cursorCreatedAt, cursorID,
		limit,
	).Scan(&rows).Error; err != nil {
		return nil, err
	}

	return rows, nil
}
