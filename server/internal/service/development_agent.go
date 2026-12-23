package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A named agent outside the materials role uses normal issue admission. The
// task and its association with the prepared checkout become visible together.
func (s *TaskService) enqueuePreparedAgent(ctx context.Context, i db.Issue, actor pgtype.UUID, id string, revision int64) error {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{WorkspaceID: i.WorkspaceID, ID: i.AssigneeID})
	if err != nil || !CanMemberInvokeAgent(ctx, q, agent, actor, i.WorkspaceID) {
		return ErrDemandForbidden
	}
	verdict, err := AgentReadiness(ctx, s.runtimeLookup(), agent)
	if err != nil {
		return err
	}
	if verdict.Blocked() {
		return ErrDemandForbidden
	}
	current := i
	err = tx.QueryRow(ctx, `SELECT i.status FROM issue i JOIN development_request a ON a.workspace_id=i.workspace_id AND a.issue_id=i.id AND a.project_id=i.project_id
 JOIN project_resource p ON p.workspace_id=i.workspace_id AND p.project_id=i.project_id AND p.id=a.resource_id AND p.resource_ref=a.binding->'resource'
 JOIN agent_runtime r ON r.id=$5 AND r.workspace_id=i.workspace_id AND r.daemon_id=p.resource_ref->>'daemon_id'
 WHERE i.id=$1 AND i.triage_state IS NULL AND i.status<>'backlog' AND i.assignee_type='agent' AND i.assignee_id=$2 AND a.id::text=$3 AND a.active AND a.stage='ready' AND a.revision=$4 AND a.run_id IS NULL
 FOR NO KEY UPDATE OF i,a FOR SHARE OF p`, i.ID, agent.ID, id, revision, agent.RuntimeID).Scan(&current.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDemandConflict
	}
	if err != nil {
		return err
	}
	if active, e := wakeupIssueActive(ctx, q, current); e != nil {
		return e
	} else if !active {
		return ErrDemandConflict
	}
	task, err := s.queueDevelopmentTask(ctx, tx, i, agent.ID, actor, "prepared_assignment", id)
	if err != nil {
		return err
	}
	if task.RuntimeID != agent.RuntimeID {
		return ErrDemandConflict
	}
	if _, err = tx.Exec(ctx, `UPDATE development_request SET stage='assigned',revision=revision+1,binding=binding||jsonb_build_object('assigned_task',$2::text) WHERE id::text=$1`, id, task.ID.String()); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.publishDeferredWorkflowHandoff(ctx, task)
	return nil
}

// A copied marker alone must never grant access to a checkout.
func claimPreparedAgent(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, t db.AgentTaskQueue, device, id string) (*protocol.DemandContext, error) {
	c := protocol.DemandContext{PreparedAgent: true, Direct: true, Interaction: true, Version: protocol.DemandVersion, Command: protocol.DemandExecute, Epoch: 1,
		WorkspaceID: ws.String(), TaskID: t.ID.String(), IssueID: t.IssueID.String(), DaemonID: device, DemandID: id}
	err := tx.QueryRow(ctx, `SELECT a.project_id::text,a.resource_id::text,a.revision,a.pmo,a.branch,coalesce(a.tech_doc_url,''),a.binding->>'run',a.binding->'result'->>'head',coalesce(a.binding->>'previous_run',''),coalesce(nullif(p.resource_ref->>'execution_mode',''),'in_place')
 FROM development_request a JOIN issue i ON i.workspace_id=a.workspace_id AND i.id=a.issue_id AND i.project_id=a.project_id
 JOIN project_resource p ON p.workspace_id=a.workspace_id AND p.id=a.resource_id AND p.project_id=a.project_id AND p.resource_ref=a.binding->'resource'
 WHERE a.workspace_id=$1 AND a.id::text=$2 AND a.issue_id=$3 AND a.active AND a.stage='assigned' AND a.binding->>'assigned_task'=$4 AND i.assignee_type='agent' AND i.assignee_id=$5 AND p.resource_ref->>'daemon_id'=$6`, ws, id, t.IssueID, t.ID.String(), t.AgentID, device).Scan(&c.ProjectID, &c.ResourceID, &c.Revision, &c.PMO, &c.Branch, &c.TechDocURL, &c.RunID, &c.PreparedHead, &c.PreviousWorkspace, &c.ExecutionMode)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDemandConflict
	}
	if err != nil {
		return nil, err
	}
	c.WorkspaceKey = c.RunID
	return &c, nil
}
