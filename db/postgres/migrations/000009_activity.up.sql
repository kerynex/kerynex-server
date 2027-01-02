ALTER TABLE users ADD COLUMN share_typing boolean NOT NULL DEFAULT true,
                  ADD COLUMN share_read boolean NOT NULL DEFAULT true;
-- This is independent of the unread cursor, which also advances on send.
ALTER TABLE user_conversations ADD COLUMN shared_read_id bigint NOT NULL DEFAULT 0,
                              ADD COLUMN read_membership bigint NOT NULL DEFAULT 0;
-- Private delivery is sparse. Receiving message 10 says nothing about message 9.
CREATE TABLE private_deliveries (
  conversation_id bigint NOT NULL,
  message_id bigint NOT NULL,
  recipient int NOT NULL REFERENCES users(id),
  author int NOT NULL REFERENCES users(id),
  PRIMARY KEY (conversation_id,message_id)
);
CREATE INDEX delivery_recipient ON private_deliveries(recipient);
CREATE INDEX delivery_author ON private_deliveries(author);
