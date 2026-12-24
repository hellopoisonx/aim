-- OpenAPI platform control-plane schema. The main IM database remains the
-- authority for users, conversations and messages; this database owns only
-- external application identity, credentials, installations, policies, webhook
-- configuration and delivery bookkeeping.

CREATE TABLE IF NOT EXISTS openapi_apps (
    app_id BIGINT PRIMARY KEY,
    owner_user_id BIGINT NOT NULL,
    kind VARCHAR(16) NOT NULL DEFAULT 'service',
    name VARCHAR(128) NOT NULL,
    nickname VARCHAR(128) NOT NULL DEFAULT '',
    avatar VARCHAR(255) NOT NULL DEFAULT 'https://implement.me',
    description VARCHAR(512) NOT NULL DEFAULT '',
    status VARCHAR(24) NOT NULL DEFAULT 'provisioning',
    shadow_user_id BIGINT NOT NULL,
    policy_version BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    CONSTRAINT chk_openapi_apps_kind CHECK (kind IN ('service', 'bot')),
    CONSTRAINT chk_openapi_apps_status CHECK (status IN ('provisioning', 'active', 'disabled', 'deleting', 'deleted')),
    CONSTRAINT uq_openapi_apps_shadow_user_id UNIQUE (shadow_user_id)
);

CREATE INDEX IF NOT EXISTS idx_openapi_apps_owner
    ON openapi_apps (owner_user_id, created_at DESC)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_openapi_apps_status
    ON openapi_apps (status, updated_at ASC)
    WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS openapi_credentials (
    credential_id BIGINT PRIMARY KEY,
    app_id BIGINT NOT NULL REFERENCES openapi_apps(app_id) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL DEFAULT '',
    credential_hash VARCHAR(64) NOT NULL,
    scopes JSONB NOT NULL DEFAULT '[]'::jsonb,
    expires_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_openapi_credentials_hash UNIQUE (credential_hash)
);

CREATE INDEX IF NOT EXISTS idx_openapi_credentials_app
    ON openapi_credentials (app_id, created_at DESC);

CREATE TABLE IF NOT EXISTS openapi_installations (
    id BIGSERIAL PRIMARY KEY,
    app_id BIGINT NOT NULL REFERENCES openapi_apps(app_id) ON DELETE CASCADE,
    conversation_id BIGINT NOT NULL,
    installer_id BIGINT NOT NULL,
    status VARCHAR(24) NOT NULL DEFAULT 'pending',
    installed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_openapi_installations_status CHECK (status IN ('pending', 'active', 'revoking', 'revoked', 'error'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_openapi_installations_live
    ON openapi_installations (app_id, conversation_id)
    WHERE status IN ('pending', 'active', 'revoking');

CREATE INDEX IF NOT EXISTS idx_openapi_installations_conversation
    ON openapi_installations (conversation_id, status);

CREATE INDEX IF NOT EXISTS idx_openapi_installations_app
    ON openapi_installations (app_id, created_at DESC);

CREATE TABLE IF NOT EXISTS openapi_policies (
    id BIGSERIAL PRIMARY KEY,
    app_id BIGINT NOT NULL REFERENCES openapi_apps(app_id) ON DELETE CASCADE,
    subject VARCHAR(160) NOT NULL DEFAULT '*',
    resource VARCHAR(128) NOT NULL,
    action VARCHAR(128) NOT NULL,
    effect VARCHAR(16) NOT NULL DEFAULT 'allow',
    priority INTEGER NOT NULL DEFAULT 0,
    conditions JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    version BIGINT NOT NULL DEFAULT 1,
    updated_by BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_openapi_policies_effect CHECK (effect IN ('allow', 'deny'))
);

CREATE INDEX IF NOT EXISTS idx_openapi_policies_app
    ON openapi_policies (app_id, priority DESC, id ASC);

CREATE TABLE IF NOT EXISTS openapi_webhooks (
    app_id BIGINT PRIMARY KEY REFERENCES openapi_apps(app_id) ON DELETE CASCADE,
    url VARCHAR(2048) NOT NULL,
    secret_hash VARCHAR(64) NOT NULL,
    events JSONB NOT NULL DEFAULT '["message.created"]'::jsonb,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS openapi_event_receipts (
    event_id VARCHAR(160) PRIMARY KEY,
    conversation_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL,
    event_timestamp BIGINT NOT NULL DEFAULT 0,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS openapi_webhook_deliveries (
    id BIGSERIAL PRIMARY KEY,
    app_id BIGINT NOT NULL REFERENCES openapi_apps(app_id) ON DELETE CASCADE,
    event_id VARCHAR(160) NOT NULL,
    event_type VARCHAR(128) NOT NULL DEFAULT 'message.created',
    conversation_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL,
    url VARCHAR(2048) NOT NULL,
    secret_hash VARCHAR(64) NOT NULL,
    payload JSONB NOT NULL,
    status VARCHAR(24) NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 8,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_until TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    delivered_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_openapi_webhook_delivery UNIQUE (app_id, event_id),
    CONSTRAINT chk_openapi_webhook_deliveries_status CHECK (status IN ('pending', 'retrying', 'delivered', 'dead'))
);

CREATE INDEX IF NOT EXISTS idx_openapi_webhook_deliveries_due
    ON openapi_webhook_deliveries (status, next_attempt_at, id)
    WHERE status IN ('pending', 'retrying');

CREATE INDEX IF NOT EXISTS idx_openapi_webhook_deliveries_app
    ON openapi_webhook_deliveries (app_id, created_at DESC);
