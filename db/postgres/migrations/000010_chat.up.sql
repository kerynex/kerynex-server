ALTER TABLE users ADD COLUMN inbox_keywords text NOT NULL DEFAULT '',
    ADD COLUMN presence_since bigint NOT NULL DEFAULT 0;
CREATE TABLE message_marks (
    user_id integer NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('saved','pin','later')),
    conversation_id bigint NOT NULL, message_id bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id,kind,conversation_id,message_id)
);
CREATE INDEX marks_by_time ON message_marks (user_id,kind,created_at DESC);
CREATE TABLE chat_states (
    user_id integer NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    conversation_id bigint NOT NULL, thread_root_id bigint NOT NULL,
    draft text NOT NULL, anchor_id bigint NOT NULL, version bigint NOT NULL,
    PRIMARY KEY(user_id,conversation_id,thread_root_id)
);
CREATE TABLE group_invites (
    group_id integer PRIMARY KEY REFERENCES groups(id) ON DELETE CASCADE,
    digest bytea UNIQUE NOT NULL,
    issuer integer NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    FOREIGN KEY (group_id,issuer) REFERENCES group_members(group_id,user_id) ON DELETE CASCADE
);
