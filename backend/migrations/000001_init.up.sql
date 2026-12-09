-- demoLark 000001_init.up.sql
-- PostgreSQL 16 Production Schema (UTC TIMESTAMPTZ, UUID v7 PK, Bounded-Context Isolation)

-- ==================== 1. identity ====================
CREATE TABLE IF NOT EXISTS users (
    id            UUID         PRIMARY KEY,
    username      VARCHAR(64)  NOT NULL,
    email         VARCHAR(255) NOT NULL,
    display_name  VARCHAR(100) NOT NULL,
    avatar_url    TEXT         NOT NULL DEFAULT '',
    password_hash VARCHAR(255) NOT NULL,
    status        VARCHAR(20)  NOT NULL DEFAULT 'active'
                  CHECK (status IN ('active', 'disabled')),
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_users_username_lower ON users (LOWER(username));
CREATE UNIQUE INDEX IF NOT EXISTS uk_users_email_lower    ON users (LOWER(email));

CREATE TABLE IF NOT EXISTS refresh_tokens (
    id          UUID         PRIMARY KEY,
    user_id     UUID         NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash  VARCHAR(64)  NOT NULL UNIQUE,
    device_info VARCHAR(255) NOT NULL DEFAULT '',
    expires_at  TIMESTAMPTZ  NOT NULL,
    revoked_at  TIMESTAMPTZ,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_user_id ON refresh_tokens (user_id);
CREATE INDEX IF NOT EXISTS idx_refresh_tokens_expires ON refresh_tokens (expires_at) WHERE revoked_at IS NULL;

-- ==================== 2. messaging (IM core) ====================
CREATE TABLE IF NOT EXISTS conversations (
    id               UUID         PRIMARY KEY,
    type             VARCHAR(16)  NOT NULL CHECK (type IN ('dm', 'group')),
    name             VARCHAR(128) NOT NULL DEFAULT '',
    avatar_url       TEXT         NOT NULL DEFAULT '',
    owner_id         UUID,
    direct_key       VARCHAR(100),
    last_seq         BIGINT       NOT NULL DEFAULT 0,
    last_msg_preview VARCHAR(200) NOT NULL DEFAULT '',
    last_message_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),

    CONSTRAINT chk_conv_direct_key CHECK (
        (type = 'dm'    AND direct_key IS NOT NULL) OR
        (type = 'group' AND direct_key IS NULL)
    )
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_conversations_direct_key
    ON conversations (direct_key)
    WHERE direct_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS conversation_members (
    conversation_id UUID        NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    user_id         UUID        NOT NULL,
    role            VARCHAR(16) NOT NULL DEFAULT 'member'
                    CHECK (role IN ('owner', 'admin', 'member')),
    last_read_seq   BIGINT      NOT NULL DEFAULT 0,
    muted           BOOLEAN     NOT NULL DEFAULT FALSE,
    pinned          BOOLEAN     NOT NULL DEFAULT FALSE,
    joined_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (conversation_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_conv_members_user_id ON conversation_members (user_id);

CREATE TABLE IF NOT EXISTS messages (
    id              UUID        PRIMARY KEY,
    conversation_id UUID        NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    seq             BIGINT      NOT NULL,
    client_msg_id   VARCHAR(64),
    sender_id       UUID,
    msg_type        VARCHAR(32) NOT NULL
                    CHECK (msg_type IN ('text', 'image', 'file', 'task_card', 'system')),
    content         JSONB       NOT NULL,
    reply_to_msg_id UUID,
    revoked_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_messages_conv_seq
    ON messages (conversation_id, seq DESC);

CREATE UNIQUE INDEX IF NOT EXISTS uk_messages_client_dedup
    ON messages (conversation_id, sender_id, client_msg_id)
    WHERE client_msg_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_messages_task_card_id
    ON messages ((content->>'task_id'))
    WHERE msg_type = 'task_card';

-- ==================== 3. collaboration (tasks) ====================
CREATE TABLE IF NOT EXISTS tasks (
    id                UUID         PRIMARY KEY,
    conversation_id   UUID         NOT NULL,
    source_message_id UUID,
    title             VARCHAR(255) NOT NULL,
    description       TEXT         NOT NULL DEFAULT '',
    creator_id        UUID         NOT NULL,
    assignee_id       UUID,
    status            VARCHAR(20)  NOT NULL DEFAULT 'todo'
                      CHECK (status IN ('todo', 'in_progress', 'done', 'cancelled')),
    priority          VARCHAR(16)  NOT NULL DEFAULT 'medium'
                      CHECK (priority IN ('low', 'medium', 'high', 'urgent')),
    due_at            TIMESTAMPTZ,
    version           INT          NOT NULL DEFAULT 1,
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tasks_conversation_status ON tasks (conversation_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tasks_assignee_status     ON tasks (assignee_id, status) WHERE assignee_id IS NOT NULL;

-- ==================== 4. file_objects (MinIO metadata) ====================
CREATE TABLE IF NOT EXISTS file_objects (
    id           UUID         PRIMARY KEY,
    uploader_id  UUID         NOT NULL,
    bucket       VARCHAR(64)  NOT NULL,
    object_key   VARCHAR(512) NOT NULL UNIQUE,
    filename     VARCHAR(255) NOT NULL,
    content_type VARCHAR(128) NOT NULL,
    size_bytes   BIGINT       NOT NULL,
    status       VARCHAR(16)  NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'uploaded')),
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
