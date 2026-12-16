CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_resource_check_active
    ON resource_check (workspace_id, subscription_id) WHERE state IN ('checking','runtime','pending');
