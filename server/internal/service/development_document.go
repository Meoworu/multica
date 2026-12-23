package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A source change does not change the Git identity. Detach the old writer
// before invalidating its evidence so a late report cannot advance the run.
func (s *TaskService) updateDocument(ctx context.Context, tx pgx.Tx, i db.Issue, d *demandRecord, actor pgtype.UUID, r DemandRequest) (json.RawMessage, error) {
	if err := d.checkConfirmationIssue(ctx, tx); err != nil {
		return nil, err
	}
	q := db.New(tx)
	var materials pgtype.UUID
	if err := tx.QueryRow(ctx, `SELECT object_id FROM resource_binding WHERE workspace_id=$1 AND subscription_id=$2 AND kind='agent' AND package_key='materials' AND NOT withdrawn`, d.WorkspaceID, d.SubscriptionID).Scan(&materials); err != nil {
		return nil, ErrDemandConflict
	}
	a, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{WorkspaceID: i.WorkspaceID, ID: materials})
	if err != nil || a.ArchivedAt.Valid || !CanMemberInvokeAgent(ctx, q, a, actor, i.WorkspaceID) {
		return nil, ErrDemandForbidden
	}
	if d.TaskID.Valid {
		d.State.DocumentWriter = d.TaskID
		d.TaskID = pgtype.UUID{}
	}
	if err = d.finishWait(ctx, tx); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `UPDATE issue_question SET status='replaced' WHERE workspace_id=$1 AND demand_id=$2 AND status='open'`, i.WorkspaceID, d.ID); err != nil {
		return nil, err
	}
	d.replaceDevelopmentDocument(r.Development.TechDocURL)
	d.State.Agent = materials
	var task db.AgentTaskQueue
	if d.State.DocumentWriter.Valid {
		d.BlockedReason = "waiting_for_writer"
	} else {
		task, err = s.queueDirectBy(ctx, tx, i, d, actor)
		if err != nil {
			return nil, err
		}
		d.TaskID = task.ID
	}
	if err = d.save(ctx, tx); err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `UPDATE development_request SET tech_doc_url=$3,actor_id=$4,
 stage=CASE WHEN $5::uuid IS NULL THEN stage ELSE 'document_wait' END,
 binding=coalesce(binding,'{}'::jsonb)||jsonb_build_object('input',$6::jsonb,'request_id',$7::text,'wait_task',$5::uuid,'initiator',coalesce(binding->>'initiator',actor_id::text))
 WHERE workspace_id=$1 AND demand_id=$2 AND active`, i.WorkspaceID, d.ID, d.State.TechDocURL, actor, d.State.DocumentWriter, r.Development, r.RequestID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 && d.State.DocumentWriter.Valid {
		return nil, ErrDemandConflict
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	if task.ID.Valid {
		s.publishDeferredWorkflowHandoff(ctx, task)
	}
	return d.view()
}

// The device heartbeat reuses the existing queue once the prior writer exits.
// Acquire the workspace first, matching the edit and reporting lock order.
func (s *TaskService) resumeDocument(ctx context.Context, i db.Issue, actor pgtype.UUID, id string) error {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	d, err := demandRead(ctx, tx, i.WorkspaceID, i.ID, true, true)
	if err != nil {
		return err
	}
	if !d.State.DocumentWriter.Valid || d.Status != "preparing" || d.TaskID.Valid {
		return nil
	}
	var ok bool
	err = tx.QueryRow(ctx, `SELECT true FROM development_request a JOIN agent_task_queue t ON t.issue_id=a.issue_id AND t.id=$4
 WHERE a.workspace_id=$1 AND a.id::text=$2 AND a.demand_id=$3 AND a.active AND a.actor_id=$5 AND a.stage='document_wait' AND t.completed_at IS NOT NULL FOR UPDATE OF a`, i.WorkspaceID, id, d.ID, d.State.DocumentWriter, actor).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	q := db.New(tx)
	a, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{WorkspaceID: i.WorkspaceID, ID: d.State.Agent})
	if err != nil {
		return err
	}
	d.State.DocumentWriter = pgtype.UUID{}
	d.BlockedReason = ""
	if !CanMemberInvokeAgent(ctx, q, a, actor, i.WorkspaceID) || a.ArchivedAt.Valid {
		d.Status, d.BlockedReason = "blocked", "assignee_unavailable"
		if err = d.save(ctx, tx); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	task, err := s.queueDirectBy(ctx, tx, i, d, actor)
	if err != nil {
		return err
	}
	d.TaskID = task.ID
	if err = d.save(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.publishDeferredWorkflowHandoff(ctx, task)
	return nil
}
