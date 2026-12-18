package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Campaigns are per workspace. Do not retain events or full payloads after
// expiry, but keep the sent marker even when the issue is reopened.
const expiredMetric = `sent_at<=now()-interval '168 hours' AND status='sent' AND
 (snapshot IS NOT NULL OR frozen_facts IS NOT NULL OR title<>'' OR result<>'' OR last_error IS NOT NULL OR
 EXISTS(SELECT FROM task_metric_event e WHERE e.workspace_id=o.workspace_id AND e.issue_id=o.issue_id))`

const eraseMetrics = `, deleted AS (
 DELETE FROM task_metric_event e USING chosen c WHERE e.workspace_id=$1 AND e.issue_id=c.issue_id
 )
 UPDATE task_metric_outbox o SET snapshot=NULL,frozen_facts=NULL,title='',result='',last_error=NULL,
 failure_count=0,failure_since=NULL,last_attempt_at=NULL,queued_at=NULL,ended_at=NULL,
 lease_id=NULL,lease_until=NULL,intent=NULL,write_uncertain=false,write_mode='full',
 status=CASE WHEN sent_at IS NULL THEN 'discarded' ELSE 'sent' END,
 target=CASE WHEN sent_at IS NOT NULL THEN target END,digest=CASE WHEN sent_at IS NOT NULL THEN digest END
 FROM chosen c WHERE o.workspace_id=$1 AND o.issue_id=c.issue_id`

func pruneSent(ctx context.Context, tx pgx.Tx, ws pgtype.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `WITH chosen AS (SELECT o.issue_id FROM task_metric_outbox o WHERE workspace_id=$1 AND `+expiredMetric+`
 ORDER BY o.issue_id LIMIT 100 FOR UPDATE SKIP LOCKED)`+eraseMetrics, ws)
	return tag.RowsAffected(), err
}

const discardable = ` AND o.status='retry' AND o.failure_since<now()-interval '720 hours'
 AND o.sent_at IS NULL AND NOT ` + metricUncertain + ` AND NOT ` + metricActive

type CleanupItem struct {
	Issue    string `json:"issue"`
	Title    string `json:"title"`
	Revision int64  `json:"revision"`
	Attempt  string `json:"attempt"`
	Bytes    int64  `json:"bytes"`
}

const metricBytes = `pg_column_size(o)::bigint+coalesce((SELECT sum(pg_column_size(e)) FROM task_metric_event e
 WHERE e.workspace_id=o.workspace_id AND e.issue_id=o.issue_id),0)`

func CleanupCandidates(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, hidden []pgtype.UUID) ([]CleanupItem, error) {
	rows, err := tx.Query(ctx, `SELECT o.issue_id::text,o.title,o.revision,coalesce(extract(epoch FROM o.last_attempt_at)::text,''),
 greatest(0,`+metricBytes+`-pg_column_size(row(o.workspace_id,o.issue_id,o.created_at,o.revision,'discarded'::text)))`+metricVisible+discardable+` ORDER BY o.issue_id`, ws, hidden)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[CleanupItem])
}

func DiscardMetrics(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, hidden []pgtype.UUID, items []CleanupItem) (int64, error) {
	data, err := json.Marshal(items)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `WITH chosen AS (SELECT o.issue_id`+metricVisible+discardable+`
 AND EXISTS(SELECT FROM jsonb_to_recordset($3::jsonb) m(issue text,revision bigint,attempt text)
 WHERE o.issue_id::text=m.issue AND o.revision=m.revision AND coalesce(extract(epoch FROM o.last_attempt_at)::text,'')=m.attempt)
 ORDER BY o.issue_id FOR UPDATE OF o SKIP LOCKED)`+eraseMetrics, ws, hidden, data)
	return tag.RowsAffected(), err
}

func metricUsage(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, hidden []pgtype.UUID) (map[string]any, error) {
	var bytes int64
	var oldest, last *int64
	var result string
	var warning bool
	err := tx.QueryRow(ctx, `WITH usage AS (
 SELECT coalesce(sum(`+metricBytes+`),0)::bigint AS bytes,min(o.queued_at) FILTER(WHERE o.sent_at IS NULL AND o.status<>'active') AS oldest
 `+metricVisible+`)
 SELECT u.bytes,(extract(epoch FROM u.oldest)*1000)::bigint,(extract(epoch FROM m.last_attempt)*1000)::bigint,
 coalesce(m.result,''),u.bytes>=500000000 OR coalesce(u.oldest<=now()-interval '720 hours',false)
 FROM usage u LEFT JOIN task_metric_maintenance m ON m.workspace_id=$1`, ws, hidden).Scan(&bytes, &oldest, &last, &result, &warning)
	return map[string]any{"bytes": bytes, "oldest": oldest, "last": last, "result": result, "warning": warning}, err
}

func maintainMetrics(ctx context.Context, pool *pgxpool.Pool, ws pgtype.UUID) error {
	tag, err := pool.Exec(ctx, `INSERT INTO task_metric_maintenance AS m(workspace_id,result)
 SELECT id,'running' FROM workspace WHERE id=$1
 ON CONFLICT(workspace_id) DO UPDATE SET result='running',last_attempt=now()
 WHERE (m.last_completed IS NULL OR m.last_completed<=now()-interval '24 hours')
 AND (m.result<>'running' OR m.last_attempt<now()-interval '30 minutes')`, ws)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	for {
		var count int64
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var e error
			count, e = pruneSent(ctx, tx, ws)
			if e != nil || count != 0 {
				return e
			}
			// A locked row is still outstanding. Do not advance the completion clock.
			done, e := tx.Exec(ctx, `UPDATE task_metric_maintenance SET last_completed=now(),result='ok',
    bytes=(SELECT coalesce(sum(`+metricBytes+`),0) FROM task_metric_outbox o WHERE o.workspace_id=$1)
    WHERE workspace_id=$1 AND NOT EXISTS(SELECT FROM task_metric_outbox o WHERE o.workspace_id=$1 AND `+expiredMetric+`)`, ws)
			if e == nil && done.RowsAffected() == 0 {
				return ErrMetricConflict
			}
			return e
		})
		if err != nil {
			_, _ = pool.Exec(ctx, "UPDATE task_metric_maintenance SET result='failed' WHERE workspace_id=$1", ws)
			return err
		}
		if count == 0 {
			return nil
		}
	}
}

// Run independently of the reporting preference, including after downtime.
func RunMetricMaintenance(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		rows, err := pool.Query(ctx, `SELECT DISTINCT workspace_id FROM task_metric_outbox`)
		if err == nil {
			var ids []pgtype.UUID
			ids, err = pgx.CollectRows(rows, pgx.RowTo[pgtype.UUID])
			for _, ws := range ids {
				if e := maintainMetrics(ctx, pool, ws); e != nil && ctx.Err() == nil {
					slog.Warn("Task metric maintenance incomplete", "error", e)
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("Task metric maintenance unavailable", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
