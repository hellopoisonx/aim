-- The aggregate search moved to the isolated search domain (aim_search).
-- Drop only the old aggregate-search indexes; keep pg_trgm and indexes still
-- used by other logic features (such as user nickname lookup).
DROP INDEX IF EXISTS idx_conversations_name_trgm;
DROP INDEX IF EXISTS idx_messages_content_text_trgm;
DROP INDEX IF EXISTS idx_messages_content_text_tsv;
