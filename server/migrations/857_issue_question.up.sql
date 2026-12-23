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
