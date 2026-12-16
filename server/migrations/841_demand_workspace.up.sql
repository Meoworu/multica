CREATE TABLE IF NOT EXISTS demand_workspace (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    issue_id uuid NOT NULL,
    actor_id uuid NOT NULL,
    cycle_id uuid,
    resource_id uuid NOT NULL,
    daemon_id text NOT NULL,
    subscription_id uuid NOT NULL,
    snapshot_id uuid,
    workflow_version text NOT NULL DEFAULT '',
    preview boolean NOT NULL DEFAULT false,
    pmo text NOT NULL CHECK (pmo <> ''),
    requested_branch text NOT NULL DEFAULT '',
    branch text NOT NULL CHECK (branch <> ''),
    remote text NOT NULL DEFAULT 'origin',
    base_sha text NOT NULL DEFAULT '',
    run_id uuid,
    feature_rel text NOT NULL DEFAULT '',
    phase text NOT NULL DEFAULT 'prepare',
    owner text NOT NULL CHECK (owner IN ('squad','flash')),
    status text NOT NULL DEFAULT 'preparing',
    revision bigint NOT NULL DEFAULT 1,
    active_task_id uuid,
    lease_epoch bigint NOT NULL DEFAULT 0,
    heartbeat timestamptz,
    blocked_reason text NOT NULL DEFAULT '',
    resume_status text NOT NULL DEFAULT '',
    round integer NOT NULL DEFAULT 1,
    attempt integer NOT NULL DEFAULT 1,
    state jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, issue_id, cycle_id)
);

CREATE TABLE IF NOT EXISTS demand_step (
    workspace_id uuid NOT NULL,
    demand_id uuid NOT NULL,
    phase text NOT NULL,
    round integer NOT NULL,
    attempt integer NOT NULL,
    task_id uuid NOT NULL,
    role_key text NOT NULL DEFAULT '',
    previous_phase text NOT NULL DEFAULT '',
    result_digest text NOT NULL DEFAULT '',
    producer_id text NOT NULL DEFAULT '',
    started_at timestamptz,
    completed_at timestamptz,
    outcome text NOT NULL DEFAULT 'running',
    evidence jsonb NOT NULL DEFAULT '{}',
    PRIMARY KEY (workspace_id,demand_id,phase,round,attempt)
);

CREATE TABLE IF NOT EXISTS demand_decision (
    workspace_id uuid NOT NULL,
    demand_id uuid NOT NULL,
    issue_id uuid NOT NULL,
    run_id uuid,
    phase text NOT NULL,
    round integer NOT NULL,
    candidate_tree text NOT NULL DEFAULT '',
    report_digest text NOT NULL DEFAULT '',
    actor_id uuid NOT NULL,
    choice text NOT NULL,
    decided_at timestamptz NOT NULL DEFAULT now(),
    publish_scope text NOT NULL DEFAULT '',
    include_history boolean NOT NULL DEFAULT false,
    PRIMARY KEY (workspace_id,demand_id,phase,round,decided_at)
);

CREATE TABLE IF NOT EXISTS demand_action (
    workspace_id uuid NOT NULL,
    demand_id uuid NOT NULL,
    run_id uuid NOT NULL,
    phase_round text NOT NULL,
    action text NOT NULL,
    target_digest text NOT NULL,
    intent jsonb NOT NULL DEFAULT '{}',
    before_sha text NOT NULL DEFAULT '',
    expected_sha text NOT NULL DEFAULT '',
    external_task_id text NOT NULL DEFAULT '',
    receipt_path text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'pending',
    PRIMARY KEY (workspace_id,run_id,phase_round,action,target_digest)
);

CREATE TABLE IF NOT EXISTS demand_archive (
    workspace_id uuid NOT NULL,
    demand_id uuid NOT NULL,
    run_id uuid NOT NULL,
    manifest_digest text NOT NULL,
    relative_path text NOT NULL,
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    sha256 text NOT NULL,
    attachment_id uuid NOT NULL,
    verified_at timestamptz,
    PRIMARY KEY (workspace_id,demand_id,run_id,manifest_digest,relative_path)
);

CREATE TABLE IF NOT EXISTS demand_request (
    workspace_id uuid NOT NULL,
    issue_id uuid NOT NULL,
    actor_id uuid NOT NULL,
    request_id text NOT NULL,
    digest text NOT NULL,
    response jsonb NOT NULL,
    PRIMARY KEY (workspace_id,issue_id,actor_id,request_id)
);
