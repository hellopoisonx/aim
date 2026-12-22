package dao

import (
	"context"
	"time"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
)

// Search projection rows are read-only bulk views used by the search domain's
// ProjectionService (real-time refresh and historical backfill). They never
// write business tables.

// SearchProjectionFriendRow is one normalized accepted friendship plus the
// owner's tag names joined into a searchable string.
type SearchProjectionFriendRow struct {
	OwnerID   int64     `gorm:"column:owner_id"`
	PeerID    int64     `gorm:"column:peer_id"`
	Status    string    `gorm:"column:status"`
	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
	Tags      string    `gorm:"column:tags"`
}

// SearchProjectionFriendApplicationRow is the canonical original-direction
// friendship row for backfill.
type SearchProjectionFriendApplicationRow struct {
	RequesterID int64     `gorm:"column:requester_id"`
	RecipientID int64     `gorm:"column:recipient_id"`
	Status      string    `gorm:"column:status"`
	CreatedAt   time.Time `gorm:"column:created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at"`
	SourceID    string    `gorm:"column:source_id"`
}

// SearchProjectionConversationRow is a conversation plus its current member
// ids aggregated in the same query.
type SearchProjectionConversationRow struct {
	ID               int64              `gorm:"column:id"`
	LastSeq          int64              `gorm:"column:last_seq"`
	ConversationType string             `gorm:"column:conversation_type"`
	IsActive         bool               `gorm:"column:is_active"`
	Name             string             `gorm:"column:name"`
	Avatar           string             `gorm:"column:avatar"`
	CreatorID        int64              `gorm:"column:creator_id"`
	CreatedAt        time.Time          `gorm:"column:created_at"`
	MemberIDs        pgtypes.Int64Array `gorm:"column:member_ids;type:bigint[]"`
}

// SearchProjectionMessageRow is a message plus the current member ids of its
// conversation aggregated in the same query.
type SearchProjectionMessageRow struct {
	ID             int64              `gorm:"column:id"`
	Seq            int64              `gorm:"column:seq"`
	ConversationID int64              `gorm:"column:conversation_id"`
	SenderID       int64              `gorm:"column:sender_id"`
	MessageType    string             `gorm:"column:message_type"`
	Content        pgtypes.JSON       `gorm:"column:content"`
	ClientMsgID    *string            `gorm:"column:client_msg_id"`
	Mentions       pgtypes.JSON       `gorm:"column:mentions"`
	CreatedAt      time.Time          `gorm:"column:created_at"`
	MemberIDs      pgtypes.Int64Array `gorm:"column:member_ids;type:bigint[]"`
}

// GetMessageByID loads one archived message.
func (s *Store) GetMessageByID(ctx context.Context, id int64) (orm.Message, error) {
	var msg orm.Message
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&msg).Error; err != nil {
		return orm.Message{}, err
	}
	return msg, nil
}

// ListSearchProjectionUsers lists user profiles by decimal id cursor.
func (s *Store) ListSearchProjectionUsers(ctx context.Context, afterSourceID string, limit int) ([]orm.UserInfo, error) {
	const query = `
SELECT id, email, status, nickname, avatar, user_type, created_at, updated_at
FROM user_info
WHERE id::text > ?
ORDER BY id::text
LIMIT ?`

	var rows []orm.UserInfo
	if err := s.db.WithContext(ctx).Raw(query, afterSourceID, limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListSearchProjectionFriendhips lists normalized accepted friendships by
// "owner:peer" source id cursor, including the owner's tag names.
func (s *Store) ListSearchProjectionFriendships(ctx context.Context, afterSourceID string, limit int) ([]SearchProjectionFriendRow, error) {
	const query = `
WITH edges AS (
    SELECT user_id AS owner_id, friend_id AS peer_id, status, created_at, updated_at
    FROM friendships
    WHERE status = 'accepted'
    UNION ALL
    SELECT friend_id AS owner_id, user_id AS peer_id, status, created_at, updated_at
    FROM friendships
    WHERE status = 'accepted'
), normalized AS (
    SELECT DISTINCT ON (owner_id, peer_id)
           owner_id, peer_id, status, created_at, updated_at
    FROM edges
    ORDER BY owner_id, peer_id, updated_at DESC
)
SELECT n.owner_id, n.peer_id, n.status, n.created_at, n.updated_at,
       COALESCE((
           SELECT string_agg(ft.name, ' ' ORDER BY ft.name)
           FROM friend_tag_assignments fta
           JOIN friend_tags ft ON ft.id = fta.tag_id AND ft.user_id = fta.user_id
           WHERE fta.user_id = n.owner_id AND fta.friend_id = n.peer_id
       ), '') AS tags
FROM normalized n
WHERE (n.owner_id::text || ':' || n.peer_id::text) > ?
ORDER BY (n.owner_id::text || ':' || n.peer_id::text)
LIMIT ?`

	var rows []SearchProjectionFriendRow
	if err := s.db.WithContext(ctx).Raw(query, afterSourceID, limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListSearchProjectionFriendApplications lists canonical original-direction
// friendship rows (one row per unordered accepted pair; pending/blocked rows
// keep their own direction).
func (s *Store) ListSearchProjectionFriendApplications(ctx context.Context, afterSourceID string, limit int) ([]SearchProjectionFriendApplicationRow, error) {
	const query = `
WITH candidates AS (
    SELECT f.user_id AS requester_id,
           f.friend_id AS recipient_id,
           f.status,
           f.created_at,
           f.updated_at,
           f.user_id::text || ':' || f.friend_id::text AS source_id
    FROM friendships f
    WHERE NOT (
        f.status = 'accepted' AND EXISTS (
            SELECT 1 FROM friendships r
            WHERE r.user_id = f.friend_id
              AND r.friend_id = f.user_id
              AND r.status = 'accepted'
              AND (r.created_at < f.created_at OR (r.created_at = f.created_at AND r.user_id < f.user_id))
        )
    )
)
SELECT requester_id, recipient_id, status, created_at, updated_at, source_id
FROM candidates
WHERE source_id > ?
ORDER BY source_id
LIMIT ?`

	var rows []SearchProjectionFriendApplicationRow
	if err := s.db.WithContext(ctx).Raw(query, afterSourceID, limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListSearchProjectionConversations lists conversations by decimal id cursor
// with current member ids.
func (s *Store) ListSearchProjectionConversations(ctx context.Context, afterSourceID string, limit int) ([]SearchProjectionConversationRow, error) {
	const query = `
SELECT c.id, c.last_seq, c.conversation_type, c.is_active, c.name, c.avatar, c.creator_id, c.created_at,
       COALESCE(array_agg(cm.user_id ORDER BY cm.user_id) FILTER (WHERE cm.user_id IS NOT NULL), '{}') AS member_ids
FROM conversations c
LEFT JOIN conversation_members cm ON cm.conversation_id = c.id
WHERE c.id::text > ?
GROUP BY c.id
ORDER BY c.id::text
LIMIT ?`

	var rows []SearchProjectionConversationRow
	if err := s.db.WithContext(ctx).Raw(query, afterSourceID, limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListSearchProjectionMessages lists messages by decimal id cursor with current
// conversation member ids.
func (s *Store) ListSearchProjectionMessages(ctx context.Context, afterSourceID string, limit int) ([]SearchProjectionMessageRow, error) {
	const query = `
SELECT m.id, m.seq, m.conversation_id, m.sender_id, m.message_type, m.content, m.client_msg_id, m.mentions, m.created_at,
       COALESCE(array_agg(cm.user_id ORDER BY cm.user_id) FILTER (WHERE cm.user_id IS NOT NULL), '{}') AS member_ids
FROM messages m
LEFT JOIN conversation_members cm ON cm.conversation_id = m.conversation_id
WHERE m.id::text > ?
GROUP BY m.id
ORDER BY m.id::text
LIMIT ?`

	var rows []SearchProjectionMessageRow
	if err := s.db.WithContext(ctx).Raw(query, afterSourceID, limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
