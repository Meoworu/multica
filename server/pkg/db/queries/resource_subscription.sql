-- name: ListResourceSubscriptions :many
SELECT * FROM resource_subscription
WHERE workspace_id = $1 AND removed_at IS NULL ORDER BY repository, branch, directory;

-- name: GetResourceSubscription :one
SELECT * FROM resource_subscription WHERE workspace_id = $1 AND id = $2;

-- name: FindResourceSource :one
SELECT * FROM resource_subscription
WHERE workspace_id = $1 AND repository = $2 AND branch = $3 AND directory = $4;

-- name: LockResourceSubscription :one
SELECT * FROM resource_subscription WHERE workspace_id = $1 AND id = $2
FOR NO KEY UPDATE NOWAIT;

-- name: SetResourceAutoUpdate :one
UPDATE resource_subscription SET revision = revision + 1, auto_update = $4
WHERE workspace_id = $1 AND id = $2 AND revision = $3 AND removed_at IS NULL
RETURNING *;

-- name: RemoveResourceSubscription :one
UPDATE resource_subscription SET revision = revision + 1, auto_update = false,
    authorized_by = NULL, removed_at = now()
WHERE workspace_id = $1 AND id = $2 AND revision = $3 AND removed_at IS NULL
RETURNING *;

-- name: CancelResourceChecks :exec
UPDATE resource_check SET state = 'cancelled', candidate = NULL
WHERE workspace_id = $1 AND subscription_id = $2 AND state IN ('checking','runtime','pending');
