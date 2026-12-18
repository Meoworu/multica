UPDATE issue SET status='in_review' WHERE status IN ('awaiting_confirmation','pending_self_test');
DELETE FROM issue_status WHERE is_system AND key IN ('awaiting_confirmation','pending_self_test');
ALTER TABLE issue_status DROP CONSTRAINT IF EXISTS issue_status_system_is_canonical,
 ADD CONSTRAINT issue_status_system_is_canonical CHECK (
        NOT is_system OR (key, category) IN (
            ('backlog', 'unstarted'), ('todo', 'unstarted'),
            ('in_progress', 'started'), ('in_review', 'started'),
            ('blocked', 'started'), ('done', 'done'), ('cancelled', 'closed')
        )
    ) NOT VALID;
ALTER TABLE issue_status VALIDATE CONSTRAINT issue_status_system_is_canonical;
