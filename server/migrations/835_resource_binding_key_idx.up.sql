CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_resource_binding_key
    ON resource_binding (workspace_id, subscription_id, kind, package_key);
