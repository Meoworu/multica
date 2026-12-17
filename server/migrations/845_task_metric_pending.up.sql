CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_metric_pending ON task_metric_event(workspace_id,issue_id,source_revision);
