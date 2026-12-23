CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS question_reply_key ON issue_question_reply(workspace_id,issue_id,reply_id);
