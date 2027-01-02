DROP TABLE private_deliveries;
ALTER TABLE user_conversations DROP COLUMN shared_read_id, DROP COLUMN read_membership;
ALTER TABLE users DROP COLUMN share_typing, DROP COLUMN share_read;
