CREATE INDEX CONCURRENTLY IF NOT EXISTS question_due ON issue_question_execution(due_at) WHERE due_at IS NOT NULL;
