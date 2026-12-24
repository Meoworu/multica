CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS question_task ON issue_question_execution(task_id) WHERE task_id IS NOT NULL;
