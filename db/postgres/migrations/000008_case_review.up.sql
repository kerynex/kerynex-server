-- Bind the original restriction at submission. Never infer one for older tickets.
ALTER TABLE safety_cases ADD COLUMN restriction_case_id bigint;
CREATE VIEW safety_review_queue AS
SELECT id, reason, restriction_case_id,
       created_at + CASE WHEN reason IN ('unsafe','abuse')
                         THEN interval '4 hours' ELSE interval '24 hours' END AS review_by
FROM safety_cases WHERE status = 'open';

-- A single delivery checkpoint per deployment. No recipients or ticket contents.
CREATE TABLE safety_alert_state (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    severity integer NOT NULL DEFAULT 0,
    sent_at timestamptz
);
INSERT INTO safety_alert_state DEFAULT VALUES;
