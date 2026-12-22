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
	WorkflowVersion string          `json:"workflow_version,omitempty"`
	WriteMode       string          `json:"writeMode"`
	Issue           string          `json:"issue"`
	Lease           string          `json:"lease"`
	Revision        int64           `json:"revision"`
	Verify          bool            `json:"verify"`
	Snapshot        json.RawMessage `json:"snapshot"`
	Digest          string          `json:"digest"`
}

// A manual batch may bypass backoff but never another sender's lease.
func ClaimMetrics(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, hidden []pgtype.UUID, r protocol.TaskMetricsRequest) ([]MetricClaim, error) {
	query := `SELECT o.issue_id` + metricVisible + ` AND ` + metricReady
	args := []any{ws, hidden, r.Target, time.UnixMilli(r.Since)}
	switch r.Mode {
	case "manual":
		if len(r.Members) < 1 || len(r.Members) > 20 {
			return nil, ErrMetricConflict
		}
		members, err := json.Marshal(r.Members)
		if err != nil {
			return nil, err
		}
		args = append(args, members)
		query += ` AND EXISTS (SELECT FROM jsonb_to_recordset($5::jsonb) m(issue text,revision bigint)
     WHERE o.issue_id::text=m.issue AND o.revision=m.revision)`
	case "auto", "":
		query += ` AND (o.lease_until IS NULL OR o.lease_until<=now())`
		if r.Mode == "" {
			query += ` AND o.status<>'held' AND NOT o.write_uncertain`
		}
	default:
		return nil, ErrMetricConflict
	}
	rows, err := tx.Query(ctx, query+metricOrder+` LIMIT 20 FOR UPDATE OF o SKIP LOCKED`, args...)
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
		snapshot, err := metricSnapshot(ctx, tx, o, r)
		if errors.Is(err, errMetricReplay) {
			if _, e := tx.Exec(ctx, `UPDATE task_metric_outbox SET status='retry',last_error='fact_conflict',lease_id=NULL,lease_until=now()+interval '9 minutes',last_attempt_at=now(),failure_since=coalesce(failure_since,now()),failure_count=failure_count+1 WHERE workspace_id=$1 AND issue_id=$2`, ws, id); e != nil {
				return nil, e
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		lease := dbid.NewV7()
		digest := resourceBlobDigest(snapshot)
		var version string
		var frozen []struct{ Kind string }
		if len(o.FrozenFacts) > 0 {
			if err = json.Unmarshal(o.FrozenFacts, &frozen); err != nil {
				return nil, err
			}
			for _, fact := range frozen {
				if fact.Kind == generalVersion {
					version = generalVersion
				}
			}
		} else {
			if err = tx.QueryRow(ctx, `SELECT coalesce((SELECT workflow_version FROM demand_workspace WHERE workspace_id=$1 AND issue_id=$2 AND workflow_version=$3 ORDER BY created_at DESC LIMIT 1),'')`, ws, id, generalVersion).Scan(&version); err != nil {
				return nil, err
			}
		}
		verify := o.Intent.Valid && r.Mode == "" || version == generalVersion && (o.Intent.Valid || o.WriteUncertain)
		mode := o.WriteMode
		if o.Intent.Valid || o.WriteUncertain {
			if o.Digest.Valid {
				digest = o.Digest.String
			}
			if o.Status == "writing" {
				mode = "minimal"
			}
		} else if o.Target.Valid && o.Target.String != r.Target {
			mode = "full"
		}
		_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET lease_id=$3,lease_until=now()+interval '5 minutes',
 status=CASE WHEN $7 THEN 'verify' ELSE 'leased' END,snapshot=$4,digest=$5,target=$6,
 last_attempt_at=now(),write_mode=$8,write_uncertain=write_uncertain OR (intent IS NOT NULL AND NOT $7),
 intent=CASE WHEN $7 THEN intent END WHERE workspace_id=$1 AND issue_id=$2`, ws, id, lease, snapshot, digest, r.Target, verify, mode)
		if err != nil {
			return nil, err
		}
		claims = append(claims, MetricClaim{version, mode, util.UUIDToString(id), util.UUIDToString(lease), o.Revision, verify, snapshot, digest})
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
	if op == "validate" {
		if o.Status != "writing" || o.Intent != o.LeaseID || o.Revision != r.Revision {
			return ErrMetricConflict
		}
		return nil
	}
	if op == "intent" || op == "dispatch" {
		// A reservation can expire safely. Only dispatch grants permission
		// to send, after a fresh issue access check in the handler.
		expected := "leased"
		if op == "dispatch" {
			expected = "reserved"
		}
		if o.Revision != r.Revision || o.Status != expected || o.Intent.Valid || (!o.WriteUncertain && (!o.EndedAt.Valid || o.EndedAt.Time.UnixMilli() < r.Since)) {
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
		if (r.Record == "" && r.Mode == "") || len(r.Record) > 256 {
			return ErrMetricConflict
		}
		_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET status='sent',sent_at=now(),record_id=nullif($3,''),write_uncertain=false,failure_since=NULL,lease_id=NULL,lease_until=NULL,intent=NULL,last_error=NULL WHERE workspace_id=$1 AND issue_id=$2`, ws, id, r.Record)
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
		if r.Mode != "" {
			reason := r.Reason
			if o.Status == "verify" && (reason == "lookup_failed" || reason == "invalid_trace") {
				// A failed verification never grants another write. Keep both the
				// original intent and the frozen destination for the next lookup.
				_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET lease_id=NULL,
 lease_until=now()+interval '9 minutes',last_error=$3,
 failure_since=coalesce(failure_since,now()),failure_count=failure_count+1
 WHERE workspace_id=$1 AND issue_id=$2`, ws, id, reason)
				return err
			}
			switch reason {
			case "auth", "rate_limited", "lookup_failed", "invalid_trace", "missing_pmo", "optional_column", "unknown_write", "write_failed":
			default:
				return ErrMetricConflict
			}
			if o.Status != "writing" && !(o.Status == "leased" && (reason == "invalid_trace" || reason == "missing_pmo" || reason == "lookup_failed")) {
				return ErrMetricConflict
			}
			_, err = tx.Exec(ctx, `UPDATE task_metric_outbox SET status='retry',lease_id=NULL,intent=NULL,
   write_uncertain=write_uncertain OR $3='unknown_write',
   write_mode=CASE WHEN $3 IN ('optional_column','unknown_write','write_failed') THEN 'minimal' ELSE write_mode END,
   failure_since=coalesce(failure_since,now()),failure_count=failure_count+1,
   lease_until=now()+interval '9 minutes',last_error=$3 WHERE workspace_id=$1 AND issue_id=$2`, ws, id, reason)
			return err
		}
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
