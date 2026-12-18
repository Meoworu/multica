package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (s *TaskService) ClaimDemand(ctx context.Context, ws pgtype.UUID, task db.AgentTaskQueue, daemonID string) (*protocol.DemandContext, error) {
	if !task.IssueID.Valid || os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return nil, nil
	}
	if s.TxStarter == nil {
		return nil, ErrDemandForbidden
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	d, err := demandRead(ctx, tx, ws, task.IssueID, true, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if d.WorkflowVersion == "direct" {
		// Only server-stamped handoffs and retries of the bound run may follow
		// an explicit start. User-controlled comments and notes are not evidence.
		var meta struct {
			Revision *int64 `json:"workflow_handoff_revision"`
		}
		handoff := task.WorkflowStep.Valid && json.Unmarshal(task.Context, &meta) == nil && meta.Revision != nil
		source := task.RetryOfTaskID
		if !source.Valid {
			source = task.RerunOfTaskID
		}
		// Automatic retries copy context, so an inherited handoff is not a new step.
		if task.ID == d.TaskID || (source.Valid && source == d.State.LastDirectTask) ||
			(!source.Valid && handoff && d.Status != "released") {
			return d.claimDirect(ctx, tx, task, daemonID)
		}
		if source.Valid {
			// Before ordinary claims were marked, a task completed before the
			// first binding is the only unambiguous discussion on this issue.
			var ordinary bool
			err := tx.QueryRow(ctx, `SELECT EXISTS (
                SELECT FROM agent_task_queue t WHERE t.id=$1 AND t.issue_id=$2 AND
                (t.context->>'ordinary_claim_id'=t.id::text OR t.completed_at < (
                    SELECT min(created_at) FROM demand_workspace WHERE workspace_id=$3 AND issue_id=$2
                )))`, source, task.IssueID, ws).Scan(&ordinary)
			if err != nil {
				return nil, err
			}
			if !ordinary {
				return nil, ErrDemandConflict
			}
		}
		// Bind the marker to this task ID so a copied context cannot authorize another task.
		if _, err := tx.Exec(ctx, `UPDATE agent_task_queue SET context=COALESCE(context,'{}'::jsonb)
            || jsonb_build_object('ordinary_claim_id',id) WHERE id=$1 AND issue_id=$2`, task.ID, task.IssueID); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	return nil, ErrDemandConflict
}
