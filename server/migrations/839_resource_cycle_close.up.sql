ALTER TABLE resource_cycle ADD COLUMN IF NOT EXISTS closed_at timestamptz;
ALTER TABLE resource_cycle ADD COLUMN IF NOT EXISTS skill_links jsonb NOT NULL DEFAULT '{}';

-- Serialize concurrent stops on the cycle, then recheck in a fresh statement.
-- A reopened issue can already have a different live generation.
CREATE OR REPLACE FUNCTION release_idle_resource_cycle(target uuid)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM resource_cycle WHERE id=target AND released_at IS NULL FOR UPDATE;
    IF FOUND THEN
        UPDATE resource_cycle c SET released_at=clock_timestamp()
        WHERE c.id=target AND c.closed_at IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM resource_execution e JOIN agent_task_queue t ON t.id=e.task_id
            WHERE e.workspace_id=c.workspace_id AND e.cycle_id=c.id
              AND t.status IN ('dispatched','running','waiting_local_directory')
        );
    END IF;
END $$;

CREATE OR REPLACE FUNCTION close_issue_resource_cycles()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE target uuid;
BEGIN
    IF NEW.status IN ('done','cancelled') OR EXISTS (
        SELECT 1 FROM issue_status s WHERE s.workspace_id=NEW.workspace_id
          AND s.key=NEW.status AND s.category IN ('done','closed')
    ) THEN
        FOR target IN UPDATE resource_cycle SET closed_at=clock_timestamp()
            WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.id AND closed_at IS NULL
            RETURNING id
        LOOP
            PERFORM release_idle_resource_cycle(target);
        END LOOP;
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION stop_resource_execution()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE target uuid;
BEGIN
    SELECT cycle_id INTO target FROM resource_execution WHERE task_id=OLD.id;
    IF FOUND THEN
        PERFORM release_idle_resource_cycle(target);
    END IF;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER resource_cycle_close AFTER UPDATE OF status ON issue
    FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status)
    EXECUTE FUNCTION close_issue_resource_cycles();
CREATE OR REPLACE TRIGGER resource_execution_stop AFTER UPDATE OF status ON agent_task_queue
    FOR EACH ROW WHEN (OLD.status IN ('dispatched','running','waiting_local_directory')
      AND NEW.status NOT IN ('dispatched','running','waiting_local_directory'))
    EXECUTE FUNCTION stop_resource_execution();
CREATE OR REPLACE TRIGGER resource_execution_delete AFTER DELETE ON agent_task_queue
    FOR EACH ROW WHEN (OLD.status IN ('dispatched','running','waiting_local_directory'))
    EXECUTE FUNCTION stop_resource_execution();
