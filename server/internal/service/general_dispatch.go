package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (s *TaskService) saveGeneral(ctx context.Context, tx pgx.Tx, i db.Issue, d *demandRecord, receipt func(json.RawMessage) error) (json.RawMessage, error) {
	var task db.AgentTaskQueue
	if d.Status == "preparing" {
		d.State.RoleKey = generalRole(d.Phase)
		a, e := d.generalAgent(ctx, tx, d.State.RoleKey)
		if e != nil {
			if !errors.Is(e, ErrDemandForbidden) {
				return nil, e
			}
			d.blockGeneral("general_binding_invalid")
		} else {
			d.State.Agent = a.ID
			task, e = s.queueDirect(ctx, tx, i, d)
			if e != nil {
				return nil, e
			}
			d.TaskID = task.ID
			d.State.General.ClaimRevision = 0
			if d.Phase == "confirm" {
				d.Status = "verifying"
			}
		}
	}
	if e := d.save(ctx, tx); e != nil {
		return nil, e
	}
	v, e := d.view()
	if e != nil {
		return nil, e
	}
	if receipt != nil {
		if e = receipt(v); e != nil {
			return nil, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	if task.ID.Valid {
		s.publishDeferredWorkflowHandoff(ctx, task)
	}
	return v, nil
}

func (d *demandRecord) claimGeneral(ctx context.Context, tx pgx.Tx, t db.AgentTaskQueue, device string) (*protocol.DemandContext, error) {
	if d.State.General.Cancelling || d.State.General.ClaimRevision != 0 || d.TaskID != t.ID || d.DaemonID != device || device == "" || t.AgentID != d.State.Agent || d.State.RoleKey != generalRole(d.Phase) || d.Status != "preparing" && d.Status != "verifying" {
		return nil, ErrDemandConflict
	}
	a, e := d.generalAgent(ctx, tx, d.State.RoleKey)
	if e != nil || a.ID != t.AgentID || a.RuntimeID != t.RuntimeID {
		return nil, ErrDemandForbidden
	}
	var cycle, snap pgtype.UUID
	e = tx.QueryRow(ctx, `SELECT x.cycle_id,p.snapshot_id FROM resource_execution x
 JOIN resource_pin p ON x.workspace_id=p.workspace_id AND p.cycle_id=x.cycle_id
 JOIN issue i ON i.workspace_id=x.workspace_id AND i.id=$4
 WHERE x.workspace_id=$1 AND x.task_id=$2 AND p.subscription_id=$3 AND i.project_id=$5 AND i.assignee_type='squad' AND i.assignee_id=$6`, d.WorkspaceID, t.ID, d.SubscriptionID, d.IssueID, d.ProjectID, d.State.Squad).Scan(&cycle, &snap)
	if e != nil || d.CycleID.Valid && (cycle != d.CycleID || snap != d.SnapshotID) {
		return nil, ErrDemandConflict
	}
	if !d.CycleID.Valid {
		_, e = tx.Exec(ctx, `UPDATE demand_workspace SET cycle_id=$3,snapshot_id=$4 WHERE workspace_id=$1 AND id=$2`, d.WorkspaceID, d.ID, cycle, snap)
		if e != nil {
			return nil, e
		}
	}
	d.Epoch++
	d.State.General.ClaimRevision = d.Revision + 1
	if d.Phase != "confirm" {
		d.Status = "active"
	}
	if e = d.save(ctx, tx); e != nil {
		return nil, e
	}
	g := d.State.General
	c := &protocol.DemandContext{
		RequirementText: g.RequirementText,
		General:         true, GeneralCapability: protocol.GeneralCapability, Version: protocol.DemandVersion, Command: protocol.DemandExecute,
		TaskID: util.UUIDToString(t.ID), IssueID: util.UUIDToString(d.IssueID), WorkspaceID: util.UUIDToString(d.WorkspaceID), ProjectID: util.UUIDToString(d.ProjectID), DemandID: util.UUIDToString(d.ID), ResourceID: util.UUIDToString(d.ResourceID), DaemonID: device, Branch: d.Branch, RunID: util.UUIDToString(d.RunID), FeatureRel: d.FeatureRel, BaseSHA: d.BaseSHA, Epoch: d.Epoch, Revision: d.Revision, Phase: d.Phase, RoleKey: d.State.RoleKey, Round: d.Round, Attempt: d.Attempt, PreviousTree: d.State.CandidateTree, PreviousInputs: g.Inputs, Answer: d.State.Answer, QuestionID: d.State.QuestionID, Feedback: g.Feedback, DecisionID: g.DecisionID}
	return c, tx.Commit(ctx)
}
