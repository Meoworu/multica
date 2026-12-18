-- name: ListMetricFacts :many
-- Only paired interactive tool events are waits. Do not fetch message payloads.
WITH facts AS (
 SELECT kind, data, source_revision FROM task_metric_event WHERE workspace_id=$1 AND issue_id=$2
), waits AS (
 SELECT f.source_revision, f.data->>'exec' AS execution, m.call_id,
   min(m.created_at) FILTER(WHERE m.type='tool_use') AS paused_at,
   min(m.created_at) FILTER(WHERE m.type='tool_result') AS resumed_at
 FROM facts f JOIN task_message m ON m.task_id=(f.data->>'id')::uuid
 WHERE f.kind='run' AND m.call_id IS NOT NULL AND m.call_id<>''
   AND m.type IN ('tool_use','tool_result')
   AND m.created_at BETWEEN (f.data->>'start')::timestamptz AND (f.data->>'end')::timestamptz
 GROUP BY f.source_revision, f.data->>'exec', m.call_id
 HAVING count(*) FILTER(WHERE m.type='tool_use')=1
    AND bool_or(m.type='tool_use' AND lower(m.tool) IN ('askuserquestion','request_user_input','request_permissions','exec_approval_request','apply_patch_approval_request'))
)
SELECT kind, data FROM (
 SELECT kind,data,source_revision FROM facts
 UNION ALL
 SELECT 'interval',jsonb_build_object('id',execution,'start',paused_at,'end',resumed_at),source_revision
 FROM waits WHERE resumed_at>paused_at
) AS combined ORDER BY source_revision;

-- name: LockMetric :one
SELECT * FROM task_metric_outbox WHERE workspace_id=$1 AND issue_id=$2 FOR UPDATE;

-- name: GetMetricStatus :one
SELECT count(*) FILTER(WHERE status IN ('pending','leased','reserved')) AS pending,
 count(*) FILTER(WHERE status='retry') AS failed,
 count(*) FILTER(WHERE status IN ('writing','verify','held')) AS uncertain,
 max(sent_at)::timestamptz AS last_sent
FROM task_metric_outbox WHERE workspace_id=$1 AND NOT preview;

-- name: PreviewMetric :one
SELECT * FROM task_metric_outbox WHERE workspace_id=$1 AND issue_id=$2
 AND NOT preview AND sent_at IS NULL AND status NOT IN ('active','discarded');
