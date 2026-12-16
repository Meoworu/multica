DROP TRIGGER IF EXISTS resource_execution_delete ON agent_task_queue;
DROP TRIGGER IF EXISTS resource_execution_stop ON agent_task_queue;
DROP TRIGGER IF EXISTS resource_cycle_close ON issue;
DROP FUNCTION IF EXISTS stop_resource_execution();
DROP FUNCTION IF EXISTS close_issue_resource_cycles();
DROP FUNCTION IF EXISTS release_idle_resource_cycle(uuid);
ALTER TABLE resource_cycle DROP COLUMN IF EXISTS skill_links;
ALTER TABLE resource_cycle DROP COLUMN IF EXISTS closed_at;
