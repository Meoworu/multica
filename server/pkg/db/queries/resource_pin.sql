-- name: ReadTaskResourceCycle :one
SELECT c.* FROM resource_execution e JOIN resource_cycle c
  ON c.id=e.cycle_id AND c.workspace_id=e.workspace_id
WHERE e.workspace_id=$1 AND e.task_id=$2 AND c.issue_id=$3 AND c.released_at IS NULL;

-- name: ListCyclePins :many
SELECT p.* FROM resource_pin p
WHERE p.workspace_id=$1 AND p.cycle_id=$2 ORDER BY p.subscription_id;

-- name: ResourceCycleChanged :one
SELECT EXISTS (
    SELECT 1 FROM resource_cycle prev
    WHERE prev.workspace_id=sqlc.arg(workspace_id) AND prev.issue_id=sqlc.arg(issue_id)
      AND prev.generation=sqlc.arg(generation)::bigint - 1
      AND (SELECT jsonb_object_agg(subscription_id::text,effective_sha256)
           FROM resource_pin p WHERE p.workspace_id=prev.workspace_id AND p.cycle_id=prev.id)
          IS DISTINCT FROM
          (SELECT jsonb_object_agg(subscription_id::text,effective_sha256)
           FROM resource_pin p WHERE p.workspace_id=prev.workspace_id AND p.cycle_id=sqlc.arg(cycle_id)::uuid)
);

-- name: DeleteIdleResourceSnapshots :exec
-- History keeps install metadata and pin digests. Pending checks carry their
-- own candidate bytes but may still need a comparison baseline.
DELETE FROM resource_snapshot r WHERE r.workspace_id=$1
AND NOT EXISTS (
  SELECT 1 FROM resource_subscription s JOIN resource_install i
    ON i.workspace_id=s.workspace_id AND i.subscription_id=s.id AND i.id=s.current_install_id
  WHERE s.workspace_id=r.workspace_id AND s.id=r.subscription_id AND i.snapshot_id=r.id
) AND NOT EXISTS (
  SELECT 1 FROM resource_check k WHERE k.workspace_id=r.workspace_id
    AND k.subscription_id=r.subscription_id AND k.state IN ('checking','runtime','pending')
    AND k.expires_at>now()
) AND NOT EXISTS (
  SELECT 1 FROM resource_pin p JOIN resource_cycle c
    ON c.id=p.cycle_id AND c.workspace_id=p.workspace_id
  WHERE p.workspace_id=r.workspace_id AND p.snapshot_id=r.id AND c.released_at IS NULL
);

-- name: DeleteIdleResourceBlobs :exec
DELETE FROM resource_blob b WHERE b.workspace_id=$1
AND b.sha256 NOT IN (
  SELECT f.value FROM resource_snapshot s, jsonb_each_text(s.resources->'files') f
  WHERE s.workspace_id=$1
);

-- name: ActiveResourceBindings :many
SELECT kind,object_id,subscription_id FROM resource_binding b
WHERE b.workspace_id=sqlc.arg(workspace_id) AND NOT b.withdrawn AND (
 (b.kind='agent' AND b.object_id=sqlc.arg(agent_id)::uuid)
 OR (b.kind='squad' AND b.object_id=sqlc.arg(squad_id)::uuid)
 OR (b.kind='skill' AND b.object_id IN (SELECT l.skill_id FROM agent_skill l
      WHERE l.agent_id=sqlc.arg(agent_id)::uuid AND l.enabled))
);

-- name: ManagedSkillIDs :many
SELECT object_id FROM resource_binding
WHERE workspace_id=$1 AND kind='skill' AND object_id=ANY(sqlc.arg(ids)::uuid[]);
