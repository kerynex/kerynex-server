ALTER TABLE messages ADD COLUMN thread_root_id BIGINT;
-- Follow only older parents within the same conversation. Abort rather
-- than silently guessing a root for a broken or cyclic reference.
CREATE INDEX messages_parent_backfill ON messages (conversation_id, reply_to_message_id)
    WHERE reply_to_message_id > 0;
WITH RECURSIVE links AS (
    SELECT m.conversation_id, m.message_id, p.message_id AS root
    FROM messages m JOIN messages p
      ON p.conversation_id=m.conversation_id AND p.message_id=m.reply_to_message_id
    WHERE m.reply_to_message_id > 0 AND p.reply_to_message_id=0 AND p.message_id<m.message_id
    UNION ALL
    SELECT m.conversation_id, m.message_id, l.root
    FROM links l JOIN messages m
      ON m.conversation_id=l.conversation_id AND m.reply_to_message_id=l.message_id
    WHERE m.reply_to_message_id > 0 AND l.message_id<m.message_id
)
UPDATE messages m SET thread_root_id=l.root FROM links l
WHERE m.conversation_id=l.conversation_id AND m.message_id=l.message_id;
DROP INDEX messages_parent_backfill;
ALTER TABLE messages ADD CONSTRAINT messages_thread_shape CHECK (
    (reply_to_message_id=0 AND thread_root_id IS NULL) OR
    (thread_root_id IS NOT NULL AND thread_root_id>0 AND
     thread_root_id<=reply_to_message_id AND reply_to_message_id<message_id)
);
CREATE INDEX messages_by_thread ON messages (conversation_id, thread_root_id, message_id)
    WHERE thread_root_id IS NOT NULL;
