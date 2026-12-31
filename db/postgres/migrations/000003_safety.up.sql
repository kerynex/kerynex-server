ALTER TABLE users ADD COLUMN retired BOOLEAN NOT NULL DEFAULT false;
CREATE TABLE safety_cases (
 id bigserial PRIMARY KEY, reporter int REFERENCES users(id), subject_id int REFERENCES users(id),
 conversation_id bigint NOT NULL DEFAULT 0, message_id bigint NOT NULL DEFAULT 0,
 reason text NOT NULL, detail text NOT NULL, status text NOT NULL DEFAULT 'open',
 response text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), closed_at timestamptz
);
CREATE UNIQUE INDEX safety_unique_report ON safety_cases(reporter,conversation_id,message_id) WHERE message_id>0;
CREATE INDEX safety_inbox ON safety_cases(reporter,id DESC);
CREATE INDEX safety_open ON safety_cases(id) WHERE status='open';
CREATE TABLE safety_actions (
 id bigserial PRIMARY KEY, case_id bigint NOT NULL, subject_id int, action text NOT NULL,
 operator_name text NOT NULL DEFAULT current_user, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sending_restrictions (
 user_id int PRIMARY KEY REFERENCES users(id), case_id bigint NOT NULL
);
CREATE TABLE agent_grants (
 id bigserial PRIMARY KEY, owner_id int NOT NULL REFERENCES users(id), agent_id int NOT NULL REFERENCES agent_profiles(user_id),
 conversation_id bigint NOT NULL, message_id bigint NOT NULL, attachment boolean NOT NULL,
 revision bigint NOT NULL, expires_at timestamptz NOT NULL,
 UNIQUE (agent_id,conversation_id,message_id)
);
CREATE INDEX grants_expiry ON agent_grants(expires_at);
CREATE INDEX grants_owner ON agent_grants(owner_id,id DESC);
CREATE INDEX grants_message ON agent_grants(conversation_id,message_id);
CREATE FUNCTION invalidate_grants() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_TABLE_NAME='group_members' THEN
  DELETE FROM agent_grants WHERE conversation_id=OLD.group_id AND OLD.user_id IN (owner_id,agent_id);
 ELSIF TG_TABLE_NAME='blocked_users' THEN
  DELETE FROM agent_grants WHERE NEW.user_id IN (owner_id,agent_id) AND NEW.blocked_user_id IN (owner_id,agent_id);
 ELSIF TG_TABLE_NAME='contacts' THEN
  DELETE FROM agent_grants WHERE conversation_id>2147483647 AND OLD.user_id IN (owner_id,agent_id) AND OLD.contact_user_id IN (owner_id,agent_id);
 ELSE
  DELETE FROM agent_grants WHERE agent_id=OLD.user_id;
 END IF;
 RETURN NULL;
END $$;
CREATE TRIGGER leave_grants AFTER DELETE ON group_members FOR EACH ROW EXECUTE FUNCTION invalidate_grants();
CREATE TRIGGER block_grants AFTER INSERT ON blocked_users FOR EACH ROW EXECUTE FUNCTION invalidate_grants();
CREATE TRIGGER unfriend_grants AFTER DELETE ON contacts FOR EACH ROW EXECUTE FUNCTION invalidate_grants();
CREATE TRIGGER change_agent_grants AFTER UPDATE OF status,webhook_url,creator_user_id ON agent_profiles FOR EACH ROW EXECUTE FUNCTION invalidate_grants();
