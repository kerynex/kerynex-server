BEGIN;
-- Drain publishers and consumers before rolling back. Refuse to lose reservations.
DO $$
BEGIN
    IF EXISTS (
        SELECT FROM message_sequences s LEFT JOIN conversations c ON c.id = s.conversation_id
        WHERE s.last_id > COALESCE(c.last_message_id, 0)
    ) THEN
        RAISE EXCEPTION 'outstanding message reservations';
    END IF;
END $$;
DROP TABLE message_sequences;
-- Stop all senders first. A rollback must not erase active limits.
DO $$
BEGIN
    LOCK TABLE verification_budgets IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT 1 FROM verification_budgets
               WHERE (expires_at > now() AND used > 0) OR cooldown_until > now()) THEN
        RAISE EXCEPTION 'active verification budgets prevent downgrade';
    END IF;
    DROP TABLE verification_budgets;
END $$;
DROP TRIGGER media_file_usage ON files;
DROP TRIGGER media_pending_usage ON media_cleanup;
DROP FUNCTION media_account();
DROP TABLE media_capacity;
DROP TABLE media_cleanup;
DROP TABLE media_links;
DROP TABLE user_updates;
DROP TABLE user_message_deltas;
DROP TABLE messages;
DROP TABLE storage_backends;
DROP TABLE message_reaction_outbox;
DROP TABLE message_reactions;
DROP TABLE message_reaction_state;

DROP TABLE IF EXISTS files;
DROP TABLE IF EXISTS user_conversations;
DROP TABLE IF EXISTS conversations;
DROP TABLE IF EXISTS group_members;
DROP TABLE IF EXISTS groups;
DROP TABLE IF EXISTS blocked_users;
DROP TABLE IF EXISTS friend_requests;
DROP TABLE IF EXISTS contacts;
DROP TABLE IF EXISTS device_sessions;
DROP TABLE IF EXISTS agent_profiles;
DROP TABLE IF EXISTS users;
DELETE FROM schema_migrations;
COMMIT;
