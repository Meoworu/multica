-- name: StoreResourceBlobs :exec
INSERT INTO resource_blob (workspace_id, sha256, content)
SELECT sqlc.arg(workspace_id)::uuid, unnest(sqlc.arg(digests)::text[]), unnest(sqlc.arg(contents)::bytea[])
ON CONFLICT (workspace_id, sha256) DO NOTHING;

-- name: CreateResourceSnapshot :one
INSERT INTO resource_snapshot (workspace_id, subscription_id, base_install_id, effective_sha256, resources)
VALUES (sqlc.arg(workspace_id), sqlc.arg(subscription_id), sqlc.arg(base_install_id),
        encode(sha256(convert_to(sqlc.arg(resources)::jsonb::text, 'UTF8')), 'hex'),
        sqlc.arg(resources)::jsonb)
RETURNING id;

-- name: ReadResourceSnapshot :one
SELECT resources, effective_sha256
FROM resource_snapshot
WHERE workspace_id = $1 AND id = $2;

-- name: ListResourceBlobs :many
SELECT sha256, content FROM resource_blob
WHERE workspace_id = $1 AND sha256 = ANY(sqlc.arg(digests)::text[]);
