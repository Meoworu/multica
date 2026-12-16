CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_demand_active_branch
    ON demand_workspace (workspace_id, resource_id, branch) WHERE status <> 'released';
