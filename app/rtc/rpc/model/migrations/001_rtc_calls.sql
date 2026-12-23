-- RTC control-plane state for LiveKit calls. Migration statements are idempotent
-- so the Compose migrate container can re-run this directory safely.

CREATE TABLE IF NOT EXISTS rtc_calls (
    id BIGINT PRIMARY KEY,
    conversation_id BIGINT NOT NULL,
    room_name TEXT NOT NULL,
    created_by BIGINT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('starting', 'active', 'ended', 'failed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at TIMESTAMPTZ NULL,
    ended_at TIMESTAMPTZ NULL,
    ended_reason TEXT NOT NULL DEFAULT '',
    max_participants INTEGER NOT NULL DEFAULT 50 CHECK (max_participants > 0),
    livekit_room_sid TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_rtc_calls_room_name
ON rtc_calls (room_name);

-- One non-terminal call per AIM conversation; failed/ended rows do not block a
-- later call. This index is the concurrency guard for StartCall.
CREATE UNIQUE INDEX IF NOT EXISTS idx_rtc_calls_one_live_conversation
ON rtc_calls (conversation_id)
WHERE status IN ('starting', 'active');

CREATE INDEX IF NOT EXISTS idx_rtc_calls_status_created
ON rtc_calls (status, created_at);

CREATE TABLE IF NOT EXISTS rtc_participants (
    id BIGINT PRIMARY KEY,
    call_id BIGINT NOT NULL REFERENCES rtc_calls (id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL,
    device_id TEXT NOT NULL,
    identity TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('joining', 'joined', 'left')),
    joined_at TIMESTAMPTZ NULL,
    left_at TIMESTAMPTZ NULL,
    last_event_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_rtc_participants_identity
ON rtc_participants (identity);

CREATE INDEX IF NOT EXISTS idx_rtc_participants_call_status
ON rtc_participants (call_id, status);

CREATE INDEX IF NOT EXISTS idx_rtc_participants_user_created
ON rtc_participants (user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS rtc_webhook_events (
    event_id TEXT PRIMARY KEY,
    call_id BIGINT NOT NULL DEFAULT 0,
    event_type TEXT NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_rtc_webhook_events_call
ON rtc_webhook_events (call_id, received_at DESC);
