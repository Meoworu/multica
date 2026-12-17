CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_metric_due ON task_metric_outbox(workspace_id,ended_at) WHERE sent_at IS NULL AND NOT preview;
