DROP MATERIALIZED VIEW IF EXISTS messages_by_thread;
ALTER TABLE messages DROP thread_root_id;
