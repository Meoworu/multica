package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var ErrMetricConflict = errors.New("metric state changed")

type MetricClaim struct {
	Issue    string          `json:"issue"`
	Lease    string          `json:"lease"`
	Revision int64           `json:"revision"`
	Verify   bool            `json:"verify"`
	Snapshot json.RawMessage `json:"snapshot"`
	Digest   string          `json:"digest"`
}

// Only the transaction claiming the row may freeze or replace a snapshot.
// Once an intent exists even a crashed sender must reconcile before another add.
func ClaimMetrics(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, hidden []pgtype.UUID, r protocol.TaskMetricsRequest) ([]MetricClaim, error) {
	rows, err := tx.Query(ctx, `SELECT o.issue_id FROM task_metric_outbox o JOIN issue i ON i.id=o.issue_id AND i.workspace_id=o.workspace_id
 WHERE o.workspace_id=$1 AND NOT o.preview AND o.sent_at IS NULL
 AND (i.project_id IS NULL OR NOT(i.project_id=ANY(coalesce($2::uuid[],'{}'))))
 AND (o.lease_until IS NULL OR o.lease_until<=now())
 AND ((o.intent IS NOT NULL AND o.target=$3 AND o.status<>'held')
 OR (o.intent IS NULL AND o.ended_at >= $4 AND o.status IN ('pending','retry','leased','reserved')))
 ORDER BY o.ended_at,o.issue_id LIMIT 20 FOR UPDATE OF o SKIP LOCKED`, ws, hidden, r.Target, time.UnixMilli(r.Since))
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[pgtype.UUID])
	if err != nil {
		return nil, err
	}
	claims := []MetricClaim{}
	q := db.New(tx)
	for _, id := range ids {
		o, err := q.LockMetric(ctx, db.LockMetricParams{WorkspaceID: ws, IssueID: id})
		if err != nil {
			return nil, err
		}
		if !o.Intent.Valid {
			var facts []db.ListMetricFactsRow
			if o.FrozenFacts != nil {
				var frozen []struct {
					Kind string
					Data json.RawMessage
				}
				if err = json.Unmarshal(o.FrozenFacts, &frozen); err != nil {
					return nil, err
				}
				for _, f := range frozen {
					facts = append(facts, db.ListMetricFactsRow{Kind: f.Kind, Data: f.Data})
				}
			} else {
				facts, err = q.ListMetricFacts(ctx, db.ListMetricFactsParams{WorkspaceID: ws, IssueID: id})
			}
			if err != nil {
				return nil, err
			}
			fields, err := MetricSnapshot(o, facts, r.Developer, r.PMOBase)
			if errors.Is(err, errMetricReplay) {
				if _, e := tx.Exec(ctx, `UPDATE task_metric_outbox SET status='held',last_error='fact_conflict',lease_id=NULL,lease_until=NULL WHERE workspace_id=$1 AND issue_id=$2`, ws, id); e != nil {
					return nil, e
				}
				continue
			}
			if err != nil {
				return nil, err
			}
			o.Snapshot, err = json.Marshal(fields)
			if err != nil {
				return nil, err
			}
		}
		lease := dbid.NewV7()
		digest := o.Digest.String
		if !o.Intent.Valid {
			digest = resourceBlobDigest(o.Snapshot)
		}
		_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET lease_id=$3,lease_until=now()+interval '5 minutes',
  status=CASE WHEN intent IS NULL THEN 'leased' ELSE 'verify' END,snapshot=$4,digest=$5,target=$6
  WHERE workspace_id=$1 AND issue_id=$2`, ws, id, lease, o.Snapshot, digest, r.Target)
		if err != nil {
			return nil, err
		}
		claims = append(claims, MetricClaim{util.UUIDToString(id), util.UUIDToString(lease), o.Revision, o.Intent.Valid, o.Snapshot, digest})
	}
	return claims, nil
}

func ApplyMetric(ctx context.Context, tx pgx.Tx, ws, id pgtype.UUID, op string, r protocol.TaskMetricsRequest) error {
	o, err := db.New(tx).LockMetric(ctx, db.LockMetricParams{WorkspaceID: ws, IssueID: id})
	if err != nil {
		return err
	}
	if o.Preview || o.Target.String != r.Target || o.Digest.String != r.Digest {
		return ErrMetricConflict
	}
	if o.SentAt.Valid {
		if op == "receipt" && r.Result == "sent" && r.Record == o.RecordID.String {
			return nil
		}
		return ErrMetricConflict
	}
	if !o.LeaseID.Valid || util.UUIDToString(o.LeaseID) != r.Lease || !o.LeaseUntil.Time.After(time.Now()) {
		return ErrMetricConflict
	}
	if op == "intent" || op == "dispatch" {
		// A reservation can expire safely. Only dispatch grants permission
		// to send, after a fresh issue access check in the handler.
		expected := "leased"
		if op == "dispatch" {
			expected = "reserved"
		}
		if o.Revision != r.Revision || o.Status != expected || o.Intent.Valid || !o.EndedAt.Valid || o.EndedAt.Time.UnixMilli() < r.Since {
			return ErrMetricConflict
		}
		if op == "intent" {
			_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET status='reserved' WHERE workspace_id=$1 AND issue_id=$2`, ws, id)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET intent=lease_id,status='writing' WHERE workspace_id=$1 AND issue_id=$2`, ws, id)
		return err
	}
	if op != "receipt" {
		return ErrMetricConflict
	}
	switch r.Result {
	case "sent":
		if r.Record == "" || len(r.Record) > 256 {
			return ErrMetricConflict
		}
		_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET status='sent',sent_at=now(),record_id=$3,lease_id=NULL,lease_until=NULL,intent=NULL,last_error=NULL WHERE workspace_id=$1 AND issue_id=$2`, ws, id, r.Record)
	case "rejected":
		// Never release a recovered or superseded intent on a late refusal.
		if o.Status != "writing" || !o.Intent.Valid || o.Intent != o.LeaseID {
			return ErrMetricConflict
		}
		_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET
          status=CASE WHEN ended_at IS NULL THEN 'active' ELSE 'retry' END,
          lease_id=NULL,intent=NULL,lease_until=now()+interval '9 minutes',last_error='write_rejected'
          WHERE workspace_id=$1 AND issue_id=$2`, ws, id)
	case "retry":
		if o.Intent.Valid {
			return ErrMetricConflict
		}
		_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET status='retry',lease_id=NULL,lease_until=now()+interval '9 minutes',last_error='query_failed' WHERE workspace_id=$1 AND issue_id=$2`, ws, id)
	case "held", "verify":
		_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET status=$3,intent=coalesce(intent,lease_id),lease_id=NULL,lease_until=now()+interval '9 minutes',last_error=$3 WHERE workspace_id=$1 AND issue_id=$2`, ws, id, r.Result)
	default:
		return ErrMetricConflict
	}
	return err
}
