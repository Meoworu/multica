-- Schema only. The preceding index migrations restore indexes independently.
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

CREATE TABLE manual_acceptance_round (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, run_id uuid NOT NULL,
 round integer NOT NULL, report jsonb NOT NULL, digest text NOT NULL,
 PRIMARY KEY (workspace_id, issue_id, run_id, round)
);
CREATE TABLE manual_acceptance_event (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, run_id uuid NOT NULL,
 reply_id text NOT NULL, actor_id uuid NOT NULL, digest text NOT NULL, payload jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (workspace_id, issue_id, run_id, reply_id)
);
CREATE FUNCTION delete_manual_acceptance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 DELETE FROM manual_acceptance_event WHERE workspace_id=OLD.workspace_id AND issue_id=OLD.id;
 DELETE FROM manual_acceptance_round WHERE workspace_id=OLD.workspace_id AND issue_id=OLD.id;
 RETURN OLD;
END $$;

CREATE OR REPLACE FUNCTION capture_metric_demand() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF current_setting('multica.metrics',true) IS DISTINCT FROM 'on' THEN RETURN NEW; END IF;
 PERFORM 1 FROM task_metric_outbox WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id FOR UPDATE;
 IF NEW.preview THEN
  UPDATE task_metric_outbox SET preview=true WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id AND NOT preview;
  RETURN NEW;
 END IF;
 IF EXISTS(SELECT FROM task_metric_outbox WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id
   AND (sent_at IS NOT NULL OR status='discarded' OR write_uncertain)) THEN RETURN NEW; END IF;
 IF TG_OP='INSERT' OR OLD.status IS DISTINCT FROM NEW.status OR OLD.run_id IS DISTINCT FROM NEW.run_id OR OLD.base_sha IS DISTINCT FROM NEW.base_sha OR OLD.blocked_reason IS DISTINCT FROM NEW.blocked_reason THEN
  INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
  VALUES(NEW.workspace_id,NEW.issue_id,'demand',NEW.id::text||':'||NEW.revision::text,'demand',
  jsonb_build_object('status',NEW.status,'reason',NEW.blocked_reason,'pmo',NEW.pmo,'branch',CASE WHEN NEW.base_sha<>'' THEN NEW.branch END,'run',NEW.run_id))
  ON CONFLICT(workspace_id,issue_id,source_kind,source_event_id) DO UPDATE SET kind='conflict'
  WHERE task_metric_event.data IS DISTINCT FROM excluded.data;
  UPDATE task_metric_outbox SET revision=revision+1,lease_id=NULL,lease_until=NULL,status='pending'
   WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id AND frozen_facts IS NULL AND ended_at IS NOT NULL AND intent IS NULL AND sent_at IS NULL;
 END IF;
 RETURN NEW;
END $$;

ALTER TABLE demand_workspace DROP CONSTRAINT demand_workspace_pmo_check,
 ADD CONSTRAINT demand_workspace_pmo_check CHECK (
  CASE WHEN workflow_version='general-v1' THEN pmo='' OR pmo ~ '^(FD|PT|TRAIN)-[0-9]{1,32}$'
       ELSE pmo<>'' END);

-- Store trusted identity before the issue trigger freezes the first snapshot.
CREATE FUNCTION capture_general_metric() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF current_setting('multica.metrics',true)='on' AND NEW.workflow_version='general-v1'
    AND NEW.phase='self_test' AND NEW.status='awaiting_user' THEN
  INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
   VALUES(NEW.workspace_id, NEW.issue_id,'general',NEW.id::text,'general-v1',
    jsonb_build_object('pmo',NEW.pmo,'branch',CASE WHEN NEW.base_sha<>'' THEN NEW.branch END,
     'timing_incomplete',coalesce((NEW.state#>>'{general,timing_incomplete}')::boolean,false)))
   ON CONFLICT DO NOTHING;
 END IF;
 RETURN NEW;
END $$;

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

CREATE TABLE IF NOT EXISTS development_request (
 id uuid PRIMARY KEY, workspace_id uuid NOT NULL, issue_id uuid NOT NULL, actor_id uuid NOT NULL,
 project_id uuid, squad_id uuid, resource_id uuid, binding jsonb, pmo text NOT NULL, branch text NOT NULL,
 tech_doc_url text, revision bigint NOT NULL DEFAULT 1, demand_id uuid, run_id uuid,
 stage text NOT NULL, reason text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true
);
CREATE TABLE IF NOT EXISTS issue_question (
 id uuid PRIMARY KEY, workspace_id uuid NOT NULL, issue_id uuid NOT NULL,
 source text NOT NULL, ask_key text NOT NULL, digest text NOT NULL, actor_id uuid NOT NULL,
 author_agent uuid NOT NULL, source_task uuid, authorization_id uuid, demand_id uuid, run_id uuid,
 phase text NOT NULL, round integer NOT NULL, question_id text NOT NULL, version integer NOT NULL DEFAULT 1,
 kind text NOT NULL, subject_id uuid NOT NULL, subject_revision bigint NOT NULL, step text NOT NULL,
 snapshot jsonb NOT NULL, allowed_actions text[] NOT NULL, comment_id uuid,
 delivery text NOT NULL DEFAULT 'pending', status text NOT NULL DEFAULT 'open', successor_id uuid,
 created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS issue_question_reply (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, question_id uuid PRIMARY KEY, reply_id text NOT NULL,
 actor_id uuid NOT NULL, digest text NOT NULL, snapshot jsonb NOT NULL, comment_id uuid,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS issue_question_execution (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, reply_id text NOT NULL, step text NOT NULL,
 target_agent uuid NOT NULL, expected_revision bigint NOT NULL, predecessor uuid, attempt integer NOT NULL DEFAULT 1,
 task_id uuid, epoch bigint, status text NOT NULL DEFAULT 'waiting', reason text NOT NULL DEFAULT '',
 due_at timestamptz DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(workspace_id,issue_id,reply_id,step)
);
