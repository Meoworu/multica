-- name: ExpireResourceChecks :exec
UPDATE resource_check SET state='expired', candidate=NULL
WHERE workspace_id=$1 AND state IN ('checking','runtime','pending') AND expires_at <= now();

-- name: StartResourceCheck :one
INSERT INTO resource_check(workspace_id,actor_id,subscription_id,source,revision,state,expires_at)
VALUES($1,$2,$3,$4,$5,'checking',now()+interval '15 minutes')
RETURNING id;

-- name: ResourceCurrentInstall :one
SELECT i.* FROM resource_install i
JOIN resource_subscription s ON s.id=i.subscription_id AND s.workspace_id=i.workspace_id AND s.current_install_id=i.id
WHERE s.workspace_id=$1 AND s.id=$2;
