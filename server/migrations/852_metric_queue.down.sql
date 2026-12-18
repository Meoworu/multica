DROP TRIGGER IF EXISTS metric_queued ON task_metric_outbox;
DROP FUNCTION IF EXISTS metric_queue_times();
ALTER TABLE task_metric_outbox DROP COLUMN IF EXISTS queued_at, DROP COLUMN IF EXISTS last_attempt_at,
 DROP COLUMN IF EXISTS failure_since, DROP COLUMN IF EXISTS failure_count,
 DROP COLUMN IF EXISTS write_mode, DROP COLUMN IF EXISTS write_uncertain;
