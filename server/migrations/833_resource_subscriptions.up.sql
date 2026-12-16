CREATE TABLE IF NOT EXISTS resource_subscription (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    repository text NOT NULL,
    branch text NOT NULL,
    directory text NOT NULL,
    authorized_by uuid,
    auto_update boolean NOT NULL DEFAULT false,
    runtime_id uuid,
    revision bigint NOT NULL DEFAULT 1,
    current_install_id uuid NOT NULL,
    checked_at timestamptz,
    check_result text NOT NULL DEFAULT 'installed',
    observed_commit text NOT NULL,
    removed_at timestamptz,
    CHECK (removed_at IS NULL OR (authorized_by IS NULL AND NOT auto_update))
);

CREATE TABLE IF NOT EXISTS resource_install (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    subscription_id uuid NOT NULL,
    git_commit text NOT NULL,
    manifest_sha256 text NOT NULL,
    manifest jsonb NOT NULL,
    snapshot_id uuid NOT NULL,
    installed_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS resource_blob (
    workspace_id uuid NOT NULL,
    sha256 text NOT NULL,
    content bytea NOT NULL,
    PRIMARY KEY (workspace_id, sha256),
    CHECK (sha256 = encode(sha256(content), 'hex'))
);

CREATE TABLE IF NOT EXISTS resource_snapshot (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    subscription_id uuid NOT NULL,
    base_install_id uuid NOT NULL,
    effective_sha256 text NOT NULL,
    resources jsonb NOT NULL
);

CREATE TABLE IF NOT EXISTS resource_binding (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    subscription_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('skill','agent','squad','workflow')),
    package_key text NOT NULL,
    object_id uuid NOT NULL,
    upstream jsonb NOT NULL,
    withdrawn boolean NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS resource_workflow (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    version text NOT NULL,
    definition jsonb NOT NULL,
    roles jsonb NOT NULL
);

CREATE TABLE IF NOT EXISTS resource_check (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    actor_id uuid NOT NULL,
    subscription_id uuid,
    source jsonb NOT NULL,
    revision bigint NOT NULL,
    candidate_commit text,
    manifest_sha256 text,
    local_sha256 text,
    candidate jsonb,
    state text NOT NULL,
    result jsonb,
    expires_at timestamptz NOT NULL
);

-- A cycle exists even when no subscribed resource is in scope.
CREATE TABLE IF NOT EXISTS resource_cycle (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    issue_id uuid NOT NULL,
    generation bigint NOT NULL,
    fixed_at timestamptz NOT NULL DEFAULT now(),
    released_at timestamptz
);

CREATE TABLE IF NOT EXISTS resource_pin (
    workspace_id uuid NOT NULL,
    cycle_id uuid NOT NULL,
    subscription_id uuid NOT NULL,
    snapshot_id uuid NOT NULL,
    effective_sha256 text NOT NULL,
    PRIMARY KEY (workspace_id, cycle_id, subscription_id)
);

CREATE TABLE IF NOT EXISTS resource_execution (
    workspace_id uuid NOT NULL,
    task_id uuid NOT NULL,
    cycle_id uuid NOT NULL,
    PRIMARY KEY (workspace_id, task_id)
);
