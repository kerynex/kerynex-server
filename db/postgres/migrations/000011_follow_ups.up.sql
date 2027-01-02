CREATE SEQUENCE follow_up_versions;
CREATE TABLE follow_up_posts (
    task_id bigint PRIMARY KEY REFERENCES agent_tasks(id) ON DELETE CASCADE,
    source_id bigint NOT NULL,
    follow_version bigint NOT NULL,
    task_version bigint NOT NULL,
    reserved_id bigint NOT NULL,
    client_id bigint NOT NULL,
    created_at bigint NOT NULL,
    retry_at timestamptz DEFAULT now() + interval '10 seconds',
    message_id bigint NOT NULL DEFAULT 0,
    CHECK (message_id = 0 OR message_id = reserved_id)
);
CREATE INDEX follow_up_reconcile ON follow_up_posts(retry_at) WHERE message_id = 0;
CREATE TABLE follow_ups (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id integer NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    conversation_id bigint NOT NULL,
    message_id bigint NOT NULL,
    version bigint NOT NULL DEFAULT nextval('follow_up_versions'),
    due_at bigint NOT NULL DEFAULT 0,
    completed boolean NOT NULL DEFAULT false,
    notified boolean NOT NULL DEFAULT false,
    task_id bigint REFERENCES agent_tasks(id) ON DELETE SET NULL,
    UNIQUE (user_id, conversation_id, message_id)
);
CREATE INDEX follow_up_list ON follow_ups(user_id,id DESC);
CREATE INDEX follow_up_due ON follow_ups(due_at,id)
    WHERE due_at > 0 AND NOT notified AND NOT completed;

-- A retry after deletion must not recreate a follow-up.
CREATE TABLE follow_up_receipts (
    user_id integer NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    request_id uuid NOT NULL,
    request_hash bytea NOT NULL,
    version bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(user_id, request_id)
);
CREATE INDEX follow_up_receipt_expiry ON follow_up_receipts(created_at);
