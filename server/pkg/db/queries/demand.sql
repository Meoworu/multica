-- name: ReserveDemand :one
INSERT INTO demand_workspace (workspace_id, issue_id, project_id, actor_id, resource_id, daemon_id, subscription_id, pmo, requested_branch, branch, remote, owner)
SELECT i.workspace_id,i.id,i.project_id,$4,r.id,$6,$7,$8,$9,$10,$11,$12
FROM issue i JOIN project_resource r ON r.workspace_id=i.workspace_id AND r.project_id=i.project_id
WHERE i.workspace_id=$1 AND i.id=$2 AND i.project_id=$3 AND r.id=$5
ON CONFLICT DO NOTHING RETURNING *;

-- name: CurrentDemand :one
SELECT * FROM demand_workspace WHERE workspace_id=$1 AND issue_id=$2
ORDER BY created_at DESC LIMIT 1;

-- name: ClaimDemandLease :one
UPDATE demand_workspace SET active_task_id=$5,lease_epoch=lease_epoch+1,
 revision=revision+1,heartbeat=now(),updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND revision=$3 AND lease_epoch=$4
AND active_task_id IS NULL AND status IN ('preparing','ready','active','delivering','archiving','archived')
RETURNING *;

-- name: SaveDemandStep :one
INSERT INTO demand_step (workspace_id,demand_id,phase,round,attempt,task_id,role_key,started_at,completed_at,outcome,evidence,result_digest)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
ON CONFLICT (workspace_id,demand_id,phase,round,attempt) DO UPDATE
 SET completed_at=excluded.completed_at,outcome=excluded.outcome,evidence=excluded.evidence,result_digest=excluded.result_digest
 WHERE demand_step.task_id=excluded.task_id AND demand_step.outcome='running'
RETURNING *;

-- name: SaveDemandDecision :one
INSERT INTO demand_decision (workspace_id,demand_id,issue_id,run_id,phase,round,candidate_tree,report_digest,actor_id,choice,publish_scope,include_history)
SELECT workspace_id,id,issue_id,run_id,phase,round,$4,$5,$6,$7,$8,$9
FROM demand_workspace d WHERE d.workspace_id=$1 AND d.id=$2 AND d.revision=$3 AND d.status='awaiting_user'
RETURNING *;

-- name: ListDemandDecisions :many
SELECT * FROM demand_decision WHERE workspace_id=$1 AND demand_id=$2 ORDER BY decided_at;

-- name: ReserveDemandAction :one
INSERT INTO demand_action (workspace_id,demand_id,run_id,phase_round,action,target_digest,intent)
VALUES ($1,$2,$3,$4,$5,$6,$7)
ON CONFLICT DO NOTHING RETURNING *;

-- name: SaveDemandArchive :one
INSERT INTO demand_archive (workspace_id,demand_id,run_id,manifest_digest,relative_path,size_bytes,sha256,attachment_id,verified_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now())
ON CONFLICT DO NOTHING RETURNING *;

-- name: ListDemandArchive :many
SELECT a.* FROM demand_archive a JOIN demand_workspace d
ON a.workspace_id=d.workspace_id AND a.demand_id=d.id AND a.run_id=d.run_id
WHERE d.workspace_id=$1 AND d.issue_id=$2 AND a.run_id=$3 AND a.manifest_digest=$4
AND a.verified_at IS NOT NULL ORDER BY a.relative_path;
