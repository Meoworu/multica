CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS question_ask ON issue_question(workspace_id,issue_id,source,ask_key);
