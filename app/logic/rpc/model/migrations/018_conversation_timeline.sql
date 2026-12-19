-- Per-conversation timeline position for every archived message, plus the
-- high-water mark each conversation exposes as timeline_cursor.
--
-- seq is allocated in the same transaction as the message INSERT
-- (UPDATE conversations SET last_seq = last_seq + 1 ... RETURNING last_seq),
-- so it is gap-free in normal operation and unique per conversation.
--
-- Backfill orders by id: message ids are Snowflake and therefore time-ordered
-- within a conversation, which is the timeline order. Every statement is
-- re-runnable.

ALTER TABLE messages ADD COLUMN IF NOT EXISTS seq BIGINT;

UPDATE messages m
SET seq = sub.rn
FROM (
    SELECT id, ROW_NUMBER() OVER (PARTITION BY conversation_id ORDER BY id) AS rn
    FROM messages
    WHERE seq IS NULL
) sub
WHERE m.id = sub.id;

ALTER TABLE messages ALTER COLUMN seq SET NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_messages_conv_seq ON messages (conversation_id, seq);

ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_seq BIGINT NOT NULL DEFAULT 0;

UPDATE conversations c
SET last_seq = sub.max_seq
FROM (
    SELECT conversation_id, MAX(seq) AS max_seq
    FROM messages
    GROUP BY conversation_id
) sub
WHERE c.id = sub.conversation_id
  AND c.last_seq < sub.max_seq;
