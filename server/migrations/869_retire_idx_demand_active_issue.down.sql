CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_demand_active_issue
    ON demand_workspace (workspace_id, issue_id) WHERE status <> 'released';
