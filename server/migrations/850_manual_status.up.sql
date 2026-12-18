ALTER TABLE issue_status DROP CONSTRAINT IF EXISTS issue_status_system_is_canonical,
 ADD CONSTRAINT issue_status_system_is_canonical CHECK (
        NOT is_system OR (key, category) IN (
            ('backlog', 'unstarted'), ('todo', 'unstarted'),
            ('in_progress', 'started'), ('in_review', 'started'),
            ('awaiting_confirmation','started'), ('pending_self_test','started'), ('blocked', 'started'), ('done', 'done'), ('cancelled', 'closed')
        )
    ) NOT VALID;
ALTER TABLE issue_status VALIDATE CONSTRAINT issue_status_system_is_canonical;

DO $$
DECLARE r record; replacement text;
BEGIN
 FOR r IN SELECT * FROM issue_status WHERE NOT is_system AND key IN ('awaiting_confirmation','pending_self_test') LOOP
  replacement := 'custom_' || left(replace(r.id::text,'-',''),25);
  UPDATE issue_status SET key=replacement WHERE id=r.id;
  UPDATE issue SET status=replacement WHERE workspace_id=r.workspace_id AND status=r.key;
 END LOOP;
END $$;
INSERT INTO issue_status(workspace_id,key,name,description,category,color,is_system,position)
SELECT w.id,s.* FROM workspace w CROSS JOIN (VALUES
    ('awaiting_confirmation', 'Awaiting confirmation', 'Waiting for a decision.', 'started', '#f59e0b', TRUE, 0),
    ('pending_self_test', 'Pending self-test', 'Waiting for manual testing.', 'started', '#6366f1', TRUE, 0)
) AS s ON CONFLICT DO NOTHING;
