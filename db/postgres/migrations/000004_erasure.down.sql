DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM account_erasure WHERE completed_at IS NULL) THEN
  RAISE EXCEPTION 'pending account removal jobs';
 END IF;
END $$;
DROP TABLE account_erasure;
ALTER TABLE media_cleanup DROP COLUMN uploader_id;
DROP INDEX safety_retention;
ALTER TABLE safety_cases DROP COLUMN receipt_hash;
