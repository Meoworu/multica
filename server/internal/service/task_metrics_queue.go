package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Keep the list, batch snapshot and lease selection on identical predicates.
const metricVisible = ` FROM task_metric_outbox o
 JOIN issue i ON i.id=o.issue_id AND i.workspace_id=o.workspace_id
 WHERE o.workspace_id=$1 AND NOT o.preview AND o.status<>'discarded'
 AND (i.project_id IS NULL OR NOT(i.project_id=ANY(coalesce($2::uuid[],'{}'))))`
const metricUncertain = `(o.write_uncertain OR o.intent IS NOT NULL)`
const metricActive = `(o.lease_id IS NOT NULL AND coalesce(o.lease_until>now(),false))`
const metricInRange = `(` + metricUncertain + ` OR o.ended_at >= $4)`
const metricReady = `o.sent_at IS NULL AND o.status IN ('pending','retry','leased','reserved','writing','held','verify')
 AND NOT ` + metricActive + ` AND ` + metricInRange + `
 AND (NOT ` + metricUncertain + ` OR o.target=$3)`
const metricOrder = ` ORDER BY o.queued_at NULLS LAST,o.issue_id`

func MetricCandidates(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, hidden []pgtype.UUID, r protocol.TaskMetricsRequest) ([]protocol.MetricMember, error) {
	rows, err := tx.Query(ctx, `SELECT o.issue_id::text,o.revision`+metricVisible+` AND `+metricReady+metricOrder, ws, hidden, r.Target, time.UnixMilli(r.Since))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[protocol.MetricMember])
}

func MetricQueue(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, hidden []pgtype.UUID, r protocol.TaskMetricsRequest) (map[string]any, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `WITH visible AS (
 SELECT o.issue_id AS issue,o.revision,o.queued_at,o.title,o.result,i.number,i.project_id,
 (extract(epoch from o.ended_at)*1000)::bigint AS triggered,
 (extract(epoch from o.last_attempt_at)*1000)::bigint AS attempted,
 o.sent_at,o.last_error,(`+metricReady+`) AS ready,`+metricInRange+` AS included,
 CASE WHEN `+metricActive+` THEN 'sending'
 WHEN o.status IN ('pending','leased','reserved') AND NOT `+metricUncertain+` THEN 'pending'
 ELSE 'failed' END AS state,
 (`+metricUncertain+` AND o.target IS DISTINCT FROM $3) AS changed
 `+metricVisible+` AND o.status<>'active'
 ), listed AS (SELECT * FROM visible WHERE included AND sent_at IS NULL),
 page AS (SELECT l.*,p.title AS project FROM listed l LEFT JOIN project p ON p.id=l.project_id AND p.workspace_id=$1
 ORDER BY queued_at NULLS LAST,issue LIMIT 20 OFFSET $5)
 SELECT jsonb_build_object('rows',coalesce((SELECT jsonb_agg(jsonb_build_object(
 'issue',issue,'revision',revision,'identifier',(SELECT issue_prefix FROM workspace WHERE id=$1)||'-'||number,
 'title',title,'project',project,'triggered',triggered,'result',result,'status',state,'attempted',attempted,
 'reason',CASE WHEN changed THEN 'target_changed' WHEN state='failed' THEN coalesce(last_error,'unknown_write') END)
 ORDER BY queued_at NULLS LAST,issue) FROM page),'[]'::jsonb),
 'total',count(*),'pending',count(*) FILTER(WHERE state='pending'),'failed',count(*) FILTER(WHERE state='failed'),
 'sending',count(*) FILTER(WHERE state='sending'),'sendable',count(*) FILTER(WHERE ready),
 'historyCount',(SELECT count(*) FROM visible WHERE NOT included AND sent_at IS NULL),
 'last',(SELECT (extract(epoch FROM max(sent_at))*1000)::bigint FROM visible),
 'reason',(SELECT CASE WHEN changed THEN 'target_changed' ELSE last_error END FROM listed WHERE state='failed' ORDER BY attempted DESC NULLS LAST LIMIT 1))
 FROM listed`, ws, hidden, r.Target, time.UnixMilli(r.Since), (r.Page-1)*20).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = json.Unmarshal(raw, &out)
	if err == nil && !r.SkipUsage {
		out["maintenance"], err = metricUsage(ctx, tx, ws, hidden)
	}
	return out, err
}

func metricSnapshot(ctx context.Context, tx pgx.Tx, o db.TaskMetricOutbox, r protocol.TaskMetricsRequest) ([]byte, error) {
	if (o.Intent.Valid || o.WriteUncertain || o.LastError.String == "missing_pmo" || o.FrozenFacts != nil) && len(o.Snapshot) > 0 {
		return o.Snapshot, nil
	}
	var facts []db.ListMetricFactsRow
	if o.FrozenFacts != nil {
		var frozen []struct {
			Kind string
			Data json.RawMessage
		}
		if err := json.Unmarshal(o.FrozenFacts, &frozen); err != nil {
			return nil, err
		}
		for _, f := range frozen {
			facts = append(facts, db.ListMetricFactsRow{Kind: f.Kind, Data: f.Data})
		}
	} else {
		var err error
		facts, err = db.New(tx).ListMetricFacts(ctx, db.ListMetricFactsParams{WorkspaceID: o.WorkspaceID, IssueID: o.IssueID})
		if err != nil {
			return nil, err
		}
	}
	// Recover missing delegation metadata only from this issue and its
	// captured run. Ambiguous bindings fall back to the snapshot title.
	var run string
	var known, ambiguous bool
	for _, row := range facts {
		var f metricFact
		if json.Unmarshal(row.Data, &f) != nil {
			continue
		}
		if (row.Kind == "demand" || row.Kind == generalVersion) && metricPMO.MatchString(f.PMO) {
			known = true
		}
		if f.Run != "" {
			if run != "" && run != f.Run {
				ambiguous = true
			}
			run = f.Run
		}
	}
	if !known && !ambiguous {
		var pmo string
		if err := tx.QueryRow(ctx, `SELECT coalesce(min(pmo),'') FROM demand_workspace
   WHERE workspace_id=$1 AND issue_id=$2 AND NOT preview AND created_at <= $3
   AND ($4::text='' OR run_id::text=$4) HAVING count(DISTINCT pmo)=1`, o.WorkspaceID, o.IssueID, o.EndedAt, run).Scan(&pmo); err == nil && metricPMO.MatchString(pmo) {
			data, _ := json.Marshal(metricFact{PMO: pmo})
			facts = append(facts, db.ListMetricFactsRow{Kind: "binding", Data: data})
		}
	}
	fields, err := MetricSnapshot(o, facts, r.Developer, r.PMOBase)
	if err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

func MetricPreview(ctx context.Context, tx pgx.Tx, ws, id pgtype.UUID, r protocol.TaskMetricsRequest) (json.RawMessage, error) {
	o, err := db.New(tx).PreviewMetric(ctx, db.PreviewMetricParams{WorkspaceID: ws, IssueID: id})
	if err != nil {
		return nil, err
	}
	if o.LeaseID.Valid && len(o.Snapshot) > 0 {
		return o.Snapshot, nil
	}
	return metricSnapshot(ctx, tx, o, r)
}
