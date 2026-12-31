ALTER TABLE messages ADD thread_root_id bigint;

CREATE MATERIALIZED VIEW IF NOT EXISTS messages_by_thread AS
    SELECT conversation_id, thread_root_id, message_id FROM messages
    WHERE conversation_id IS NOT NULL AND thread_root_id IS NOT NULL AND message_id IS NOT NULL
    PRIMARY KEY ((conversation_id, thread_root_id), message_id)
    WITH CLUSTERING ORDER BY (message_id ASC) AND synchronous_updates = true;
