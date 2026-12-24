CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS development_active ON development_request(workspace_id,issue_id) WHERE active;
