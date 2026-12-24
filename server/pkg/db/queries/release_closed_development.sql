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
