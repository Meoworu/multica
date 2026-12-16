CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_resource_binding_owner
    ON resource_binding (workspace_id, kind, object_id) WHERE NOT withdrawn;
