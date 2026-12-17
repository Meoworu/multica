DROP TRIGGER IF EXISTS metric_demand ON demand_workspace;
DROP TRIGGER IF EXISTS metric_run ON agent_task_queue;
DROP TRIGGER IF EXISTS metric_issue ON issue;
DROP FUNCTION IF EXISTS capture_metric_demand();
DROP FUNCTION IF EXISTS capture_metric_run();
DROP FUNCTION IF EXISTS capture_metric_issue();
