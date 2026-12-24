-- name: LockIssueQuestion :one
SELECT * FROM issue_question WHERE workspace_id=$1 AND issue_id=$2 AND id=$3 FOR UPDATE;

-- name: FindIssueQuestion :one
SELECT * FROM issue_question WHERE workspace_id=$1 AND issue_id=$2 AND source=$3 AND ask_key=$4;

-- name: ListIssueQuestions :many
SELECT sqlc.embed(q), r.reply_id, r.actor_id AS reply_actor, r.snapshot AS reply_snapshot, r.created_at AS replied_at,
 e.target_agent,e.status AS execution_status,e.reason,e.attempt,e.step AS execution_step
FROM issue_question q
LEFT JOIN issue_question_reply r ON r.workspace_id=q.workspace_id AND r.issue_id=q.issue_id AND r.question_id=q.id
LEFT JOIN issue_question_execution e ON e.workspace_id=q.workspace_id AND e.issue_id=q.issue_id AND e.reply_id=r.reply_id AND e.step=q.step
WHERE q.workspace_id=$1 AND q.issue_id=$2
AND (sqlc.narg(before_id)::uuid IS NULL OR q.id < sqlc.narg(before_id))
AND (sqlc.narg(comments)::uuid[] IS NULL OR q.comment_id=ANY(sqlc.narg(comments)))
AND (sqlc.arg(question)::text='' OR q.question_id=sqlc.arg(question) OR q.id::text=sqlc.arg(question))
AND (sqlc.arg(key_filter)::text='' OR q.ask_key=sqlc.arg(key_filter) OR q.source='agent' AND q.ask_key=q.source_task::text||'/'||sqlc.arg(key_filter))
AND (sqlc.narg(run)::uuid IS NULL OR q.run_id=sqlc.narg(run))
ORDER BY q.id DESC LIMIT 101;

-- name: AnswerIssueQuestion :execrows
UPDATE issue_question SET status='answered'
WHERE workspace_id=$1 AND issue_id=$2 AND id=$3 AND status='open' AND delivery='sent' AND actor_id=$4;

-- name: SaveOrdinaryQuestion :one
INSERT INTO issue_question(id,workspace_id,issue_id,source,ask_key,digest,actor_id,author_agent,source_task,phase,round,question_id,kind,subject_id,subject_revision,step,snapshot,allowed_actions,comment_id,delivery)
VALUES($1,$2,$3,'agent',$4,$5,$6,$7,$8,'agent',1,$9,'agent',$10,1,'answer',$11,ARRAY['answer'],$10,'sent')
RETURNING id;

-- name: SaveOrdinaryReply :exec
WITH accepted AS (
 UPDATE issue_question SET status='answered' WHERE issue_question.workspace_id=$1 AND issue_question.issue_id=$2 AND issue_question.comment_id=$3 AND source='agent' AND (kind='agent' OR issue_question.actor_id=$4) AND status='open'
 RETURNING issue_question.id,issue_question.workspace_id,issue_question.issue_id,$4::uuid AS actor_id
)
INSERT INTO issue_question_reply(workspace_id,issue_id,question_id,actor_id,reply_id,digest,snapshot,comment_id)
SELECT workspace_id,issue_id,id,actor_id,sqlc.arg(reply_id)::text,sqlc.arg(digest)::text,sqlc.arg(snapshot)::jsonb,sqlc.arg(answer_id)::uuid FROM accepted;

-- name: LockCoordinatorQuestion :one
SELECT q.id FROM issue_question q JOIN development_request a ON a.workspace_id=q.workspace_id AND a.issue_id=q.issue_id AND a.id=q.authorization_id
WHERE q.workspace_id=$1 AND q.issue_id=$2 AND q.id=$3 AND q.actor_id=$4 AND a.revision=$5 AND q.subject_revision=a.revision
AND a.id::text=sqlc.arg(auth_key)::text AND a.active AND a.demand_id IS NULL AND q.kind='coordinator' AND q.status='open'
FOR UPDATE OF a,q;

-- name: ReleaseClosedDevelopment :exec
WITH closing AS (
    SELECT w.id,w.active_task_id
    FROM demand_workspace w JOIN development_request a
      ON a.workspace_id=w.workspace_id AND a.issue_id=w.issue_id AND a.demand_id=w.id
    WHERE a.workspace_id=sqlc.arg(workspace_id)::uuid AND a.issue_id=sqlc.arg(issue_id)::uuid
      AND a.active AND a.binding ? 'run' AND w.workflow_version='direct' AND w.status<>'released'
    FOR NO KEY UPDATE OF w NOWAIT
), retired AS (
    UPDATE demand_workspace w
    SET status='released', active_task_id=NULL, revision=w.revision+1, updated_at=now(), blocked_reason='issue_closed'
    FROM closing WHERE w.id=closing.id
    RETURNING w.id,closing.active_task_id
)
UPDATE development_request a
SET active=false, stage='released', revision=a.revision+1, reason='issue_closed',
    binding=a.binding||jsonb_strip_nulls(jsonb_build_object('wait_task',
        (SELECT r.active_task_id FROM retired r WHERE r.id=a.demand_id)))
WHERE a.workspace_id=sqlc.arg(workspace_id)::uuid AND a.issue_id=sqlc.arg(issue_id)::uuid
  AND a.active AND a.binding ? 'run'
  AND (a.run_id IS NULL OR a.demand_id IN (SELECT id FROM retired));
