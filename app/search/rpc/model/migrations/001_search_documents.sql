-- search_documents stores only source references, permission metadata and the
-- inverted index. It intentionally has no content/text/title/snippet columns.
CREATE TABLE IF NOT EXISTS search_documents (
    id BIGSERIAL PRIMARY KEY,
    source_type TEXT NOT NULL,
    source_id TEXT NOT NULL,
    user_id BIGINT NOT NULL DEFAULT 0,
    friend_id BIGINT NOT NULL DEFAULT 0,
    conversation_id BIGINT NOT NULL DEFAULT 0,
    message_id BIGINT NOT NULL DEFAULT 0,
    visible_user_ids BIGINT[] NOT NULL DEFAULT '{}',
    is_public BOOLEAN NOT NULL DEFAULT FALSE,
    search_vector TSVECTOR NULL,
    source_created_at TIMESTAMPTZ NOT NULL,
    source_updated_at TIMESTAMPTZ NOT NULL,
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_at TIMESTAMPTZ NULL,
    last_event_id BIGINT NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_search_documents_source
ON search_documents (source_type, source_id);

CREATE INDEX IF NOT EXISTS idx_search_documents_vector
ON search_documents USING gin (search_vector)
WHERE NOT is_deleted;

CREATE INDEX IF NOT EXISTS idx_search_documents_visible
ON search_documents USING gin (visible_user_ids)
WHERE NOT is_deleted;

CREATE INDEX IF NOT EXISTS idx_search_documents_cursor
ON search_documents (source_created_at DESC, id DESC)
WHERE NOT is_deleted;

CREATE INDEX IF NOT EXISTS idx_search_documents_message_conv
ON search_documents (conversation_id, source_created_at DESC, id DESC)
WHERE source_type = 'message' AND NOT is_deleted;
