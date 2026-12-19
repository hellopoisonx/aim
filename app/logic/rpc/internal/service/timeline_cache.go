package service

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/hellopoisonx/aim/app/logic/rpc/model/orm"
	sharedcache "github.com/hellopoisonx/aim/app/shared/cache"
	"github.com/hellopoisonx/aim/app/shared/pgtypes"
)

// TimelineCache keeps the newest messages of a conversation in Redis.
//
// A large group does not receive the message body with the cursor push: the
// client pulls it through the timeline endpoint. Without a cache every member
// of such a group hits PostgreSQL for the same rows, so the archive step warms
// the window and the timeline read serves it from there.
type TimelineCache interface {
	// Put stores one archived message in the conversation window.
	Put(ctx context.Context, msg orm.Message) error
	// Range returns the messages after afterSeq (oldest first) and the newest
	// seq the window knows about.
	Range(ctx context.Context, conversationID int64, afterSeq int64, limit int32) ([]orm.Message, int64, error)
	// MarkDirty flags a conversation whose window may be missing messages.
	MarkDirty(ctx context.Context, conversationID int64) error
	// IsDirty reports whether the window must not be served.
	IsDirty(ctx context.Context, conversationID int64) (bool, error)

	// SetLatest records the conversation's archived high-water seq so a window
	// hit can compute has_more without a database round trip.
	SetLatest(ctx context.Context, conversationID int64, seq int64) error
	// Latest returns the recorded high-water seq, or sharedcache.ErrNotFound
	// when the window has no mark yet.
	Latest(ctx context.Context, conversationID int64) (int64, error)
}

// cachedMessage is the wire shape of one window entry.
type cachedMessage struct {
	ID             int64           `json:"id"`
	Seq            int64           `json:"seq"`
	ConversationID int64           `json:"conversation_id"`
	SenderID       int64           `json:"sender_id"`
	MessageType    string          `json:"message_type"`
	Content        json.RawMessage `json:"content"`
	ClientMsgID    string          `json:"client_msg_id,omitempty"`
	Mentions       json.RawMessage `json:"mentions,omitempty"`
	CreatedAt      int64           `json:"created_at"`
}

// RedisTimelineCache stores the window in Redis.
type RedisTimelineCache struct {
	window *sharedcache.TimelineWindow
}

// NewRedisTimelineCache adapts a timeline window to the service layer. A nil
// window disables the cache: every call is a no-op.
func NewRedisTimelineCache(window *sharedcache.TimelineWindow) *RedisTimelineCache {
	return &RedisTimelineCache{window: window}
}

// Put stores one message in the conversation window.
func (c *RedisTimelineCache) Put(ctx context.Context, msg orm.Message) error {
	if c == nil || c.window == nil {
		return nil
	}

	payload, err := encodeCachedMessage(msg)
	if err != nil {
		return err
	}

	return c.window.Put(ctx, msg.ConversationID, msg.Seq, strconv.FormatInt(msg.ID, 10), payload)
}

// Range returns the window entries after afterSeq and the newest seq of the
// window.
func (c *RedisTimelineCache) Range(ctx context.Context, conversationID int64, afterSeq int64, limit int32) ([]orm.Message, int64, error) {
	if c == nil || c.window == nil {
		return nil, 0, nil
	}

	items, newestSeq, err := c.window.Range(ctx, conversationID, afterSeq, int(limit))
	if err != nil {
		return nil, 0, err
	}

	messages := make([]orm.Message, 0, len(items))
	for _, item := range items {
		msg, err := decodeCachedMessage(item.Payload)
		if err != nil {
			return nil, 0, err
		}
		messages = append(messages, msg)
	}

	return messages, newestSeq, nil
}

// MarkDirty flags a conversation whose window may be missing messages.
func (c *RedisTimelineCache) MarkDirty(ctx context.Context, conversationID int64) error {
	if c == nil || c.window == nil {
		return nil
	}

	return c.window.MarkDirty(ctx, conversationID)
}

// IsDirty reports whether the window must not be served.
func (c *RedisTimelineCache) IsDirty(ctx context.Context, conversationID int64) (bool, error) {
	if c == nil || c.window == nil {
		return false, nil
	}

	return c.window.IsDirty(ctx, conversationID)
}

// SetLatest records the conversation's archived high-water seq.
func (c *RedisTimelineCache) SetLatest(ctx context.Context, conversationID int64, seq int64) error {
	if c == nil || c.window == nil {
		return nil
	}

	return c.window.SetLatest(ctx, conversationID, seq)
}

// Latest returns the recorded high-water seq, or sharedcache.ErrNotFound when
// the window has no mark yet.
func (c *RedisTimelineCache) Latest(ctx context.Context, conversationID int64) (int64, error) {
	if c == nil || c.window == nil {
		return 0, sharedcache.ErrNotFound
	}

	return c.window.Latest(ctx, conversationID)
}

// encodeCachedMessage renders a message as the window payload.
func encodeCachedMessage(msg orm.Message) (string, error) {
	payload := cachedMessage{
		ID:             msg.ID,
		Seq:            msg.Seq,
		ConversationID: msg.ConversationID,
		SenderID:       msg.SenderID,
		MessageType:    msg.MessageType,
		Content:        json.RawMessage(msg.Content),
		Mentions:       json.RawMessage(msg.Mentions),
		CreatedAt:      msg.CreatedAt.UnixMilli(),
	}
	if msg.ClientMsgID != nil {
		payload.ClientMsgID = *msg.ClientMsgID
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	return string(raw), nil
}

// decodeCachedMessage restores a message from the window payload.
func decodeCachedMessage(payload string) (orm.Message, error) {
	var cached cachedMessage
	if err := json.Unmarshal([]byte(payload), &cached); err != nil {
		return orm.Message{}, err
	}

	msg := orm.Message{
		ID:             cached.ID,
		Seq:            cached.Seq,
		ConversationID: cached.ConversationID,
		SenderID:       cached.SenderID,
		MessageType:    cached.MessageType,
		Content:        pgtypes.JSON(cached.Content),
		Mentions:       pgtypes.JSON(cached.Mentions),
		CreatedAt:      time.UnixMilli(cached.CreatedAt).UTC(),
	}
	if cached.ClientMsgID != "" {
		clientMsgID := cached.ClientMsgID
		msg.ClientMsgID = &clientMsgID
	}

	return msg, nil
}
