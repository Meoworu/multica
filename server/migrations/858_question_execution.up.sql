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
