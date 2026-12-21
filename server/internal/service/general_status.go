package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const generalTerminal = `(i.status IN ('cancelled','done') OR EXISTS(
 SELECT FROM issue_status s WHERE s.workspace_id=i.workspace_id AND s.key=i.status AND s.category IN ('done','closed')))`

func lockGeneralIssue(ctx context.Context, tx pgx.Tx, ws, id pgtype.UUID) (bool, error) {
	var terminal bool
	err := tx.QueryRow(ctx, `SELECT `+generalTerminal+` FROM issue i WHERE i.workspace_id=$1 AND i.id=$2 FOR NO KEY UPDATE OF i`, ws, id).Scan(&terminal)
	return terminal, err
}

// Reconcile durable completions, including the window between reporting a
// candidate and closing the agent queue row. No client polling is required.
func (s *TaskService) RunGeneral(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		rows, e := pool.Query(ctx, `SELECT d.workspace_id,d.id FROM demand_workspace d
 JOIN issue i ON i.id=d.issue_id AND i.workspace_id=d.workspace_id
 LEFT JOIN agent_task_queue t ON t.id=d.active_task_id
 WHERE d.workflow_version=$1 AND d.status<>'released' AND
 (t.completed_at IS NOT NULL OR `+generalTerminal+` OR d.state#>>'{general,cancelling}'='true')
 ORDER BY d.updated_at LIMIT 64`, generalVersion)
		if e != nil {
			slog.Warn("general sweep", "err", e)
			continue
		}
		type pending struct{ WS, ID pgtype.UUID }
		ids, e := pgx.CollectRows(rows, pgx.RowToStructByPos[pending])
		if e != nil {
			slog.Warn("general completion lookup", "err", e)
			continue
		}
		for _, row := range ids {
			if e = s.finishGeneral(ctx, row.WS, row.ID); e != nil && !errors.Is(e, pgx.ErrNoRows) {
				slog.Warn("general completion", "err", e)
			}
		}
	}
}

func (d *demandRecord) generalTiming(ctx context.Context, tx pgx.Tx, t db.AgentTaskQueue) (bool, error) {
	var enabled, frozen, complete bool
	e := tx.QueryRow(ctx, `SELECT current_setting('multica.metrics',true) IS NOT DISTINCT FROM 'on',
 EXISTS(SELECT FROM task_metric_outbox WHERE workspace_id=$1 AND issue_id=$2 AND frozen_facts IS NOT NULL),
 EXISTS(SELECT FROM task_metric_event WHERE workspace_id=$1 AND issue_id=$2 AND kind='run' AND data->>'id'=$3::uuid::text AND data->>'end' IS NOT NULL)`, d.WorkspaceID, d.IssueID, t.ID).Scan(&enabled, &frozen, &complete)
	if e != nil || !enabled || frozen {
		return true, e
	}
	if !complete && t.StartedAt.Valid && t.CompletedAt.Valid && !t.CompletedAt.Time.Before(t.StartedAt.Time) {
		// Reconstruct only this task's timestamps. A missing run is represented
		// explicitly instead of silently charging zero time to review.
		_, e = tx.Exec(ctx, `INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
 SELECT $1,$2,'task',t.id::text||':'||extract(epoch from t.started_at)::text,'run',
 jsonb_build_object('exec',t.id::text||':'||extract(epoch from t.started_at)::text,'id',t.id,'start',t.started_at,'end',t.completed_at,'role','general-review','demand',$4::uuid,'round',$5::int)
 FROM agent_task_queue t WHERE t.id=$3 AND t.issue_id=$2
 ON CONFLICT(workspace_id,issue_id,source_kind,source_event_id) DO UPDATE SET data=task_metric_event.data||jsonb_build_object('end',excluded.data->'end')`, d.WorkspaceID, d.IssueID, t.ID, d.ID, d.Round)
		if e != nil {
			return false, e
		}
		complete = true
	}
	return d.State.General.ready(time.Now().UTC(), complete), nil
}

func (s *TaskService) finishGeneral(ctx context.Context, ws, id pgtype.UUID) error {
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	d, e := demandRead(ctx, tx, ws, id, false, true)
	if e != nil {
		return e
	}
	if d.WorkflowVersion != generalVersion || d.Status == "released" {
		return nil
	}
	q := db.New(tx)
	terminal, e := lockGeneralIssue(ctx, tx, ws, d.IssueID)
	if e != nil {
		return e
	}
	i, e := q.GetIssue(ctx, d.IssueID)
	if e != nil {
		return e
	}
	g := d.State.General
	stopping := g.Cancelling || terminal
	var t db.AgentTaskQueue
	if d.TaskID.Valid {
		t, e = q.GetAgentTask(ctx, d.TaskID)
		if e != nil {
			return e
		}
		if !t.CompletedAt.Valid {
			if !stopping {
				return nil
			}
			// Cancel through the normal task path outside the demand row lock.
			if e = tx.Rollback(ctx); e != nil {
				return e
			}
			_, e = s.CancelTask(ctx, t.ID)
			return e
		}
	} else if !stopping {
		return nil
	}
	if stopping {
		d.releaseGeneral()
		if terminal && i.Status != "cancelled" {
			d.State.AcceptanceResult = "closed_externally"
		}
		if e = d.save(ctx, tx); e != nil {
			return e
		}
		return tx.Commit(ctx)
	}
	ev := g.Pending
	var notice *events.Event
	switch {
	case i.WorkspaceID != ws || i.ProjectID != d.ProjectID || assignedSquad(i) != d.State.Squad:
		d.blockGeneral("issue_changed")
	case ev == nil || t.Status != "completed":
		d.blockGeneral("missing_successful_receipt")
	default:
		if d.Phase == "review" && ev.Review != nil && ev.Review.Verdict == "PASS" {
			ready, err := d.generalTiming(ctx, tx, t)
			if err != nil {
				return err
			}
			if !ready {
				if d.Status == "waiting_metrics" {
					return nil
				}
				d.Status = "waiting_metrics"
				if e = d.save(ctx, tx); e != nil {
					return e
				}
				return tx.Commit(ctx)
			}
		}
		if _, e = tx.Exec(ctx, `UPDATE demand_step SET outcome='completed',completed_at=$4,started_at=$5 WHERE workspace_id=$1 AND demand_id=$2 AND task_id=$3`, ws, d.ID, t.ID, t.CompletedAt, t.StartedAt); e != nil {
			return e
		}
		notice, e = d.advanceGeneral(ctx, tx, t.ID, ev)
		if e != nil {
			return e
		}
	}
	d.TaskID = pgtype.UUID{}
	g.Pending = nil
	_, e = s.saveGeneral(ctx, tx, i, d, nil)
	if e == nil && notice != nil && s.Bus != nil {
		s.Bus.Publish(*notice)
	}
	return e
}
