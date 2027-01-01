-- A verified request with no matching account gets a neutral receipt.
-- Neither the challenge nor the address is needed to read the result.
CREATE TABLE deletion_receipts (
    receipt_hash bytea PRIMARY KEY CHECK (octet_length(receipt_hash) = 32),
    user_id integer UNIQUE REFERENCES account_erasure(user_id),
    issued_at timestamptz NOT NULL DEFAULT now()
);

CREATE VIEW deletion_progress AS
SELECT r.receipt_hash,
       CASE
           WHEN r.user_id IS NULL OR (e.stage = 'done' AND e.completed_at IS NOT NULL) THEN 'cleanup_complete'
           WHEN r.issued_at <= now() - interval '24 hours' THEN 'cleanup_delayed'
           WHEN e.stage = 'files' THEN 'cleanup_files'
           WHEN e.stage = 'updates' THEN 'cleanup_updates'
           ELSE 'cleanup_messages'
       END AS status,
       CASE WHEN r.user_id IS NULL THEN r.issued_at
            WHEN e.stage = 'done' THEN e.completed_at END + interval '30 days' AS expires_at
FROM deletion_receipts r LEFT JOIN account_erasure e ON e.user_id = r.user_id;
