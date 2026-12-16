package service

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// A stale heartbeat alone cannot release the old writer. A replacement must
// additionally obtain the on-device ownership lock and verify action receipts.
func (d *demandRecord) resume(ctx context.Context, tx pgx.Tx) error {
	if d.Status == "released" || d.Status == "awaiting_user" || d.BlockedReason == "review_limit" {
		return ErrDemandConflict
	}
	if d.TaskID.Valid {
		var terminal bool
		err := tx.QueryRow(ctx, `SELECT t.status IN ('completed','failed','cancelled') FROM agent_task_queue t JOIN agent a ON a.id=t.agent_id WHERE a.workspace_id=$1 AND t.issue_id=$2 AND t.id=$3`, d.WorkspaceID, d.IssueID, d.TaskID).Scan(&terminal)
		if err != nil || !terminal {
			return fmt.Errorf("%w: recovery_unverified", ErrDemandConflict)
		}
		_, err = tx.Exec(ctx, `UPDATE demand_step SET outcome='aborted' WHERE workspace_id=$1 AND demand_id=$2 AND task_id=$3 AND outcome='running'`, d.WorkspaceID, d.ID, d.TaskID)
		if err != nil {
			return err
		}
		d.finishAttempt()
	} else if d.Status != "blocked" && d.Status != "cancelled_retained" {
		return ErrDemandConflict
	}
	if d.ResumeStatus != "" {
		d.Status = d.ResumeStatus
	}
	if d.Status == "blocked" || d.Status == "cancelled_retained" {
		return ErrDemandConflict
	}
	if d.BlockedReason != "dispatch_unavailable" && d.Status != "awaiting_user" {
		d.Attempt++
	}
	d.State.Recovering = true
	d.BlockedReason = ""
	d.ResumeStatus = ""
	return nil
}
