CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS question_comment ON issue_question(comment_id) WHERE comment_id IS NOT NULL;
