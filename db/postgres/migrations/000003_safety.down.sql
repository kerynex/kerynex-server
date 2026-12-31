DROP TRIGGER leave_grants ON group_members;
DROP TRIGGER block_grants ON blocked_users;
DROP TRIGGER unfriend_grants ON contacts;
DROP TRIGGER change_agent_grants ON agent_profiles;
DROP FUNCTION invalidate_grants();
DROP TABLE agent_grants, sending_restrictions, safety_actions, safety_cases;
ALTER TABLE users DROP COLUMN retired;
