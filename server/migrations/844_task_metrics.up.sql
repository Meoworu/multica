CREATE TABLE IF NOT EXISTS task_metric_event (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL,
 source_kind text NOT NULL, source_event_id text NOT NULL,
 occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 source_revision bigint GENERATED ALWAYS AS IDENTITY,
 kind text NOT NULL, data jsonb NOT NULL,
 PRIMARY KEY(workspace_id,issue_id,source_kind,source_event_id)
);
CREATE TABLE IF NOT EXISTS task_metric_outbox (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, revision bigint NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL, ended_at timestamptz, result text NOT NULL DEFAULT '',
 title text NOT NULL, status text NOT NULL DEFAULT 'active', target text, record_id text UNIQUE,
 snapshot jsonb, digest text, lease_id uuid, lease_until timestamptz,
 intent uuid, last_error text, sent_at timestamptz, preview boolean NOT NULL DEFAULT false,
 PRIMARY KEY(workspace_id,issue_id)
);
