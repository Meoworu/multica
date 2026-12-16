CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_resource_subscription_source
    ON resource_subscription (workspace_id, repository, branch, directory);
