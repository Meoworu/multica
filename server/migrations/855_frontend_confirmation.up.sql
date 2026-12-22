CREATE TABLE IF NOT EXISTS confirmation_event (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, demand_id uuid NOT NULL,
 seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, event_key text NOT NULL,
 digest text NOT NULL DEFAULT '', detail jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(workspace_id,demand_id,event_key)
);
CREATE TABLE IF NOT EXISTS confirmation_notice (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, demand_id uuid NOT NULL, run_id uuid NOT NULL,
 question_id uuid NOT NULL, attempts integer NOT NULL DEFAULT 0, due_at timestamptz DEFAULT now(), comment_id uuid,
 PRIMARY KEY(workspace_id,demand_id,run_id,question_id)
);
CREATE TABLE IF NOT EXISTS confirmation_decision (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, demand_id uuid NOT NULL, run_id uuid NOT NULL,
 question_id uuid NOT NULL, version text NOT NULL, finding_id text NOT NULL,
 actor_id uuid NOT NULL, action text NOT NULL CHECK(action IN ('fix','ignore')), risk text NOT NULL,
 decided_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,demand_id,run_id,question_id,version,finding_id)
);
