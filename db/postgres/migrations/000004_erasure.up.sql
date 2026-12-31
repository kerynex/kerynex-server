ALTER TABLE safety_cases ADD COLUMN receipt_hash bytea UNIQUE;
CREATE INDEX safety_retention ON safety_cases(closed_at) WHERE closed_at IS NOT NULL;
ALTER TABLE media_cleanup ADD COLUMN uploader_id int;
UPDATE media_cleanup q SET uploader_id=f.uploader_id FROM files f WHERE f.file_id=q.file_id;
CREATE INDEX cleanup_uploader ON media_cleanup(uploader_id);
CREATE TABLE account_erasure (
 user_id integer PRIMARY KEY REFERENCES users(id),
 stage text NOT NULL DEFAULT 'messages' CHECK (stage IN ('messages','updates','files','done')),
 partition_id bigint NOT NULL DEFAULT 0,
 position_id bigint NOT NULL DEFAULT 0,
 attempts integer NOT NULL DEFAULT 0,
 retry_at timestamptz NOT NULL DEFAULT now(),
 requested_at timestamptz NOT NULL DEFAULT now(),
 completed_at timestamptz
);
INSERT INTO account_erasure(user_id) SELECT id FROM users WHERE retired;
CREATE INDEX erasure_pending ON account_erasure(retry_at) WHERE completed_at IS NULL;
