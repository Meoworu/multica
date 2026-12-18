-- name: ManualReplyDigest :one
SELECT digest FROM manual_acceptance_event WHERE workspace_id=$1 AND issue_id=$2 AND run_id=$3 AND reply_id=$4 AND actor_id=$5;
