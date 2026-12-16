CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_resource_cycle_generation
    ON resource_cycle (workspace_id, issue_id, generation);
