-- Kerynex PostgreSQL Schema
--
-- This file defines the complete PostgreSQL schema for the Kerynex
-- backend. It is the single source of truth for relational data.
-- Initialize a fresh database with the server migration command.

-- ============================================================
-- Unified account table (users + agents share ID space)
-- ============================================================
CREATE TABLE users (
    id            serial       PRIMARY KEY,
    username      varchar(32)  NOT NULL UNIQUE,
    phone         varchar(20)  UNIQUE,            -- User only; NULL for Agent
    email         varchar(255) UNIQUE,            -- User only; NULL for Agent
    password_hash varchar(255),                   -- User only; optional
    nickname      varchar(64)  NOT NULL DEFAULT '',
    avatar_url    text         NOT NULL DEFAULT '',
    signature     varchar(200) NOT NULL DEFAULT '',
    username_changed_at bigint NOT NULL DEFAULT 0, -- 0 = never customized
    account_type  smallint     NOT NULL,          -- 1=USER, 2=AGENT
    created_at    bigint       NOT NULL,          -- Unix ms
    updated_at    bigint       NOT NULL           -- Unix ms
);

CREATE INDEX idx_users_phone ON users (phone) WHERE phone IS NOT NULL;
CREATE INDEX idx_users_email ON users (email) WHERE email IS NOT NULL;
CREATE INDEX idx_users_account_type ON users (account_type);

ALTER SEQUENCE users_id_seq RESTART WITH 10000;

-- ============================================================
-- Agent extended profile
-- ============================================================
CREATE TABLE agent_profiles (
    user_id              int         PRIMARY KEY REFERENCES users(id),
    creator_user_id      int         NOT NULL REFERENCES users(id),
    -- Auth
    token_hash           text        NOT NULL,
    token_prefix         varchar(12) NOT NULL DEFAULT '',
    secret_key           text        NOT NULL DEFAULT '',
    -- Delivery
    webhook_url          text        NOT NULL DEFAULT '',  -- non-empty = enabled
    delivery_mode        smallint    NOT NULL DEFAULT 1,   -- 1=WEBHOOK, 2=WEBSOCKET
    -- Mini App
    mini_app_enabled         boolean  NOT NULL DEFAULT false,
    mini_app_url             text     NOT NULL DEFAULT '',
    mini_app_allowed_origins text[]   NOT NULL DEFAULT '{}',
    mini_app_permissions     smallint NOT NULL DEFAULT 0,
    -- Profile
    visibility           smallint    NOT NULL DEFAULT 2,   -- 1=PUBLIC, 2=PRIVATE
    ip_whitelist         text[]      NOT NULL DEFAULT '{}',
    commands             bytea       NOT NULL DEFAULT '',
    status               smallint    NOT NULL DEFAULT 1,   -- 1=ACTIVE, 2=DELETED
    is_system_agent      boolean     NOT NULL DEFAULT false,
    -- Timestamps
    deleted_at           bigint      NOT NULL DEFAULT 0,   -- Unix ms; 0 = not deleted
    created_at           bigint      NOT NULL,             -- Unix ms
    updated_at           bigint      NOT NULL              -- Unix ms
);

CREATE INDEX idx_agent_profiles_creator ON agent_profiles (creator_user_id);
CREATE INDEX idx_agent_profiles_status_visibility ON agent_profiles (status, visibility);

-- ============================================================
-- Device sessions (User only, Agent does not use)
-- ============================================================
CREATE TABLE device_sessions (
    id                bigserial    PRIMARY KEY,
    user_id           int          NOT NULL REFERENCES users(id),
    device_id         varchar(128) NOT NULL,
    session_id        uuid         NOT NULL DEFAULT gen_random_uuid(),
    device_type       smallint     NOT NULL,       -- 1=iOS, 2=Android, 3=Web, 4=Desktop, 5=CLI
    device_name       varchar(128) NOT NULL DEFAULT '',
    device_model      varchar(128) NOT NULL DEFAULT '',
    os_version        varchar(64)  NOT NULL DEFAULT '',
    app_version       varchar(64)  NOT NULL DEFAULT '',
    push_token        text         NOT NULL DEFAULT '',
    push_platform     smallint     NOT NULL DEFAULT 0, -- 0=none, 2=FCM
    login_ip          varchar(45)  NOT NULL DEFAULT '',
    refresh_token_hash varchar(64)  NOT NULL UNIQUE,
    access_token_hash varchar(64)  NOT NULL DEFAULT '',
    login_at          bigint       NOT NULL,       -- Unix ms
    last_active_at    bigint       NOT NULL         -- Unix ms
);

CREATE UNIQUE INDEX idx_device_sessions_user_device ON device_sessions (user_id, device_id);

-- ============================================================
-- Contacts (bidirectional relationship)
-- ============================================================
CREATE TABLE contacts (
    id              bigserial PRIMARY KEY,
    user_id         int       NOT NULL REFERENCES users(id),
    contact_user_id int       NOT NULL REFERENCES users(id),
    alias           varchar(64) NOT NULL DEFAULT '',
    created_at      bigint    NOT NULL              -- Unix ms
);

CREATE UNIQUE INDEX idx_contacts_pair ON contacts (user_id, contact_user_id);
CREATE INDEX idx_contacts_reverse ON contacts (contact_user_id);

-- ============================================================
-- Friend requests
-- ============================================================
CREATE TABLE friend_requests (
    id           bigserial PRIMARY KEY,
    from_user_id int       NOT NULL REFERENCES users(id),
    to_user_id   int       NOT NULL REFERENCES users(id),
    message      varchar(200) NOT NULL DEFAULT '',
    status       smallint  NOT NULL DEFAULT 1,      -- 1=PENDING, 2=ACCEPTED, 3=REJECTED
    created_at   bigint    NOT NULL,                -- Unix ms
    handled_at   bigint    NOT NULL DEFAULT 0       -- Unix ms; 0 = not handled
);

CREATE INDEX idx_friend_requests_to_pending ON friend_requests (to_user_id, status) WHERE status = 1;
CREATE UNIQUE INDEX idx_friend_requests_pending_pair ON friend_requests (from_user_id, to_user_id) WHERE status = 1;
CREATE INDEX idx_friend_requests_pair ON friend_requests (from_user_id, to_user_id);

-- ============================================================
-- Blocked users (unidirectional)
-- ============================================================
CREATE TABLE blocked_users (
    id              bigserial PRIMARY KEY,
    user_id         int    NOT NULL REFERENCES users(id),
    blocked_user_id int    NOT NULL REFERENCES users(id),
    blocked_at      bigint NOT NULL                 -- Unix ms
);

CREATE UNIQUE INDEX idx_blocked_users_pair ON blocked_users (user_id, blocked_user_id);
CREATE INDEX idx_blocked_users_reverse ON blocked_users (blocked_user_id);

-- ============================================================
-- Groups
-- ============================================================
CREATE TABLE groups (
    id          serial   PRIMARY KEY,
    name        varchar(30) NOT NULL,
    avatar_url  text     NOT NULL DEFAULT '',
    description text     NOT NULL DEFAULT '',
    owner_id    int      NOT NULL REFERENCES users(id),
    status      smallint NOT NULL DEFAULT 1,        -- 1=NORMAL, 2=DISSOLVED
    created_at  bigint   NOT NULL,                  -- Unix ms
    updated_at  bigint   NOT NULL                   -- Unix ms
);

ALTER SEQUENCE groups_id_seq RESTART WITH 10000;

-- ============================================================
-- Group members
-- ============================================================
CREATE TABLE group_members (
    id          bigserial PRIMARY KEY,
    group_id    int      NOT NULL REFERENCES groups(id),
    user_id     int      NOT NULL REFERENCES users(id),
    member_type smallint NOT NULL,                  -- 1=USER, 2=AGENT
    role        smallint NOT NULL DEFAULT 2,        -- 1=OWNER, 2=MEMBER
    joined_at   bigint   NOT NULL                   -- Unix ms
);

CREATE UNIQUE INDEX idx_group_members_pair ON group_members (group_id, user_id);
CREATE INDEX idx_group_members_user ON group_members (user_id);

-- ============================================================
-- Conversations (deterministic ID encoding)
-- ============================================================
CREATE TABLE conversations (
    id                     bigint   PRIMARY KEY,    -- deterministic encoding
    type                   smallint NOT NULL,       -- 1=PRIVATE, 2=GROUP
    last_message_id        bigint   NOT NULL DEFAULT 0,
    last_message_time      bigint   NOT NULL DEFAULT 0, -- Unix ms
    created_at             bigint   NOT NULL        -- Unix ms
);

-- ============================================================
-- User conversations (per-user conversation state)
-- ============================================================
CREATE TABLE user_conversations (
    conversation_id      bigint  NOT NULL REFERENCES conversations(id),
    user_id              int     NOT NULL REFERENCES users(id),
    last_read_message_id bigint  NOT NULL DEFAULT 0,
    is_muted             boolean NOT NULL DEFAULT false,
    is_deleted           boolean NOT NULL DEFAULT false,
    max_deleted_message_id bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (conversation_id, user_id)
);

CREATE INDEX idx_user_conversations_user ON user_conversations (user_id);

-- ============================================================
-- Files (media metadata)
-- ============================================================
CREATE TABLE files (
    file_id           varchar(36)  PRIMARY KEY,     -- UUID v7
    uploader_id       int          NOT NULL REFERENCES users(id),
    purpose           smallint     NOT NULL,        -- 1=AVATAR, 2=GROUP_AVATAR, 3=MESSAGE
    content_type      varchar(128) NOT NULL,
    file_name         varchar(255) NOT NULL,
    size              bigint       NOT NULL,        -- bytes
    checksum          varchar(64)  NOT NULL DEFAULT '',
    width             int          NOT NULL DEFAULT 0,
    height            int          NOT NULL DEFAULT 0,
    duration_ms       bigint       NOT NULL DEFAULT 0,
    thumbnail_file_id varchar(36)  NOT NULL DEFAULT '',
    public_url        text         NOT NULL DEFAULT '', -- AVATAR/GROUP_AVATAR only
    created_at        bigint       NOT NULL         -- Unix ms
);

CREATE INDEX idx_files_uploader ON files (uploader_id);

CREATE TABLE message_reaction_state (
    conversation_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL,
    revision BIGINT NOT NULL DEFAULT 0,
    closed BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (conversation_id, message_id)
);

CREATE TABLE message_reactions (
    conversation_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL,
    user_id INTEGER NOT NULL,
    emoji TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (conversation_id, message_id, user_id, emoji),
    FOREIGN KEY (conversation_id, message_id) REFERENCES message_reaction_state ON DELETE CASCADE
);
CREATE INDEX message_reactors_page ON message_reactions (conversation_id, message_id, emoji, user_id);

CREATE TABLE message_reaction_outbox (
    id BIGSERIAL PRIMARY KEY,
    user_id INTEGER NOT NULL DEFAULT 0,
    conversation_id BIGINT NOT NULL,
    payload BYTEA NOT NULL,
    is_message BOOLEAN NOT NULL DEFAULT FALSE,
    created_at BIGINT NOT NULL
);

-- Both processes must agree on the backend even when they start concurrently.
CREATE TABLE storage_backends (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    message_backend TEXT NOT NULL CHECK (message_backend IN ('postgres', 'scylla')),
    update_backend TEXT NOT NULL CHECK (update_backend IN ('postgres', 'scylla'))
);

CREATE TABLE messages (
    conversation_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL,
    client_message_id BIGINT NOT NULL,
    sender_id INTEGER NOT NULL,
    msg_type SMALLINT NOT NULL,
    body BYTEA NOT NULL,
    status SMALLINT NOT NULL,
    reply_to_message_id BIGINT NOT NULL,
    reply_context BYTEA,
    metadata JSONB NOT NULL,
    updated_at BIGINT NOT NULL,
    edited BOOLEAN NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (conversation_id, message_id)
);

CREATE TABLE user_message_deltas (
    user_id BIGINT NOT NULL,
    conversation_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL,
    op_type SMALLINT NOT NULL,
    delta_body BYTEA,
    updated_at BIGINT NOT NULL,
    PRIMARY KEY (user_id, conversation_id, message_id)
);

CREATE TABLE user_updates (
    user_id BIGINT NOT NULL,
    sn INTEGER NOT NULL,
    body BYTEA NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (user_id, sn)
);

CREATE TABLE media_links (
 file_id varchar(36) REFERENCES files(file_id),
 conversation_id bigint NOT NULL,
 message_id bigint NOT NULL,
 PRIMARY KEY(file_id, conversation_id, message_id)
);
CREATE TABLE media_cleanup (
 file_id varchar(36) PRIMARY KEY,
 store text NOT NULL,
 object_key text NOT NULL,
 due_at timestamptz NOT NULL,
 reserved_bytes bigint NOT NULL DEFAULT 0 CHECK (reserved_bytes >= 0),
 attempts integer NOT NULL DEFAULT 0
);
CREATE INDEX media_cleanup_due ON media_cleanup(store,due_at);

CREATE INDEX media_cleanup_backlog ON media_cleanup(due_at);
CREATE INDEX media_cleanup_retries ON media_cleanup(attempts) WHERE attempts>0;

-- Serialize storage admission and usage changes on a single row.
CREATE TABLE media_capacity (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 committed bigint NOT NULL CHECK (committed >= 0),
 reserved bigint NOT NULL CHECK (reserved >= 0)
);
INSERT INTO media_capacity(committed,reserved) VALUES (0,0);

CREATE FUNCTION media_account() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_TABLE_NAME='files' THEN
  UPDATE media_capacity SET committed=committed
    + CASE WHEN TG_OP='DELETE' THEN 0 ELSE greatest(NEW.size,16384) END
    - CASE WHEN TG_OP='INSERT' THEN 0 ELSE greatest(OLD.size,16384) END;
 ELSE
  UPDATE media_capacity SET reserved=reserved+coalesce(NEW.reserved_bytes,0)-coalesce(OLD.reserved_bytes,0);
 END IF;
 RETURN NULL;
END;
$$;
CREATE TRIGGER media_file_usage AFTER INSERT OR DELETE OR UPDATE OF size ON files
 FOR EACH ROW EXECUTE FUNCTION media_account();
CREATE TRIGGER media_pending_usage AFTER INSERT OR DELETE OR UPDATE OF reserved_bytes ON media_cleanup
 FOR EACH ROW EXECUTE FUNCTION media_account();

-- Shared by login, registration and password recovery. Subject and owner are
-- digests, never raw addresses, IPs, codes or session tokens.
CREATE TABLE verification_budgets (
    scope text NOT NULL CHECK (scope IN ('global', 'ip', 'identity')),
    subject bytea NOT NULL CHECK (octet_length(subject) = 32),
    used integer NOT NULL CHECK (used >= 0),
    expires_at timestamptz NOT NULL,
    cooldown_until timestamptz,
    owner bytea CHECK (octet_length(owner) = 32),
    PRIMARY KEY (scope, subject)
);
CREATE INDEX verification_budgets_expiry_idx ON verification_budgets (expires_at);

-- The sync consumer updates conversation previews asynchronously. Reserve IDs
-- separately so an acknowledged publish survives concurrent writers and restarts.
CREATE TABLE message_sequences (
    conversation_id bigint PRIMARY KEY,
    last_id bigint NOT NULL CHECK (last_id > 0)
);
