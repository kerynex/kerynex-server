CREATE TABLE IF NOT EXISTS messages (
    conversation_id    bigint,
    message_id         bigint,
    client_message_id  bigint,
    sender_id          int,
    msg_type           tinyint,
    body               blob,
    status             tinyint,
    reply_to_message_id bigint,
    reply_context      blob,
    metadata           map<text, text>,
    updated_at         bigint,
    edited             boolean,
    created_at         bigint,
    PRIMARY KEY (conversation_id, message_id)
) WITH CLUSTERING ORDER BY (message_id ASC)
    AND compaction = {'class': 'TimeWindowCompactionStrategy',
                      'compaction_window_unit': 'DAYS',
                      'compaction_window_size': 1};

CREATE MATERIALIZED VIEW IF NOT EXISTS messages_by_sender AS
    SELECT conversation_id, sender_id, message_id, status, created_at
    FROM messages
    WHERE conversation_id IS NOT NULL
      AND sender_id IS NOT NULL
      AND message_id IS NOT NULL
    PRIMARY KEY ((conversation_id, sender_id), message_id)
    WITH CLUSTERING ORDER BY (message_id DESC);

CREATE TABLE IF NOT EXISTS user_message_deltas (
    user_id         bigint,
    conversation_id bigint,
    message_id      bigint,
    op_type         tinyint,
    delta_body      blob,
    updated_at      bigint,
    PRIMARY KEY ((user_id, conversation_id), message_id)
) WITH CLUSTERING ORDER BY (message_id DESC);

CREATE TABLE IF NOT EXISTS user_updates (
    user_id    bigint,
    sn         int,
    body       blob,
    created_at bigint,
    PRIMARY KEY (user_id, sn)
) WITH CLUSTERING ORDER BY (sn ASC);
