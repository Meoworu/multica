package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (s *TaskService) ClaimDemand(ctx context.Context, ws pgtype.UUID, task db.AgentTaskQueue, daemonID string, capabilities ...string) (*protocol.DemandContext, error) {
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
	var marker struct {
		Key      string `json:"managed_workspace"`
		Prepared string `json:"prepared_assignment"`
	}
	_ = json.Unmarshal(task.Context, &marker)
	if marker.Prepared != "" {
		if !slices.Contains(capabilities, protocol.PreparedAgentCapability) {
			return nil, ErrDemandConflict
		}
		return claimPreparedAgent(ctx, tx, ws, task, daemonID, marker.Prepared)
	}
	d, err := demandRead(ctx, tx, ws, task.IssueID, true, true)
	if marker.Key != "" && (err != nil || !d.State.Interaction || d.State.WorkspaceKey != marker.Key || d.WorkflowVersion != "direct") {
		return nil, ErrDemandConflict
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if d.State.Interaction && (!slices.Contains(capabilities, protocol.InteractionCapability) || !slices.Contains(capabilities, protocol.ConfirmationCapability) || d.CycleID.Valid && d.State.Release == "") {
		return nil, fmt.Errorf("%w: upgrade daemon or restore frontend_interaction_v1 release", ErrDemandConflict)
	}
	if d.State.Materials != nil && (!slices.Contains(capabilities, protocol.MaterialsCapability) || d.State.Materials.Version != protocol.MaterialsInputVersion) {
		return nil, fmt.Errorf("%w: materials_confirmation_v2 requires an updated execution runtime", ErrDemandConflict)
	}
	if d.WorkflowVersion == generalVersion {
		if task.ID != d.TaskID && (task.ChatSessionID.Valid || task.IsLeaderTask) {
			return nil, nil
		}
		return d.claimGeneral(ctx, tx, task, daemonID)
	}
	if d.WorkflowVersion == "direct" {
		if d.State.DocumentWriter.Valid {
			return nil, ErrDemandConflict
		}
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
		var memberHandoff bool
		// Only a leader carrying the platform recovery signal for the failed step
		// may re-dispatch that step. Keep unrelated user discussions ordinary.
		if !source.Valid && !task.IsLeaderTask && !task.ChatSessionID.Valid && d.Status == "blocked" && task.TriggerCommentID.Valid && task.UsageSquadID.Valid {
			var leader, linked bool
			err = tx.QueryRow(ctx, `SELECT src.is_leader_task AND src.agent_id=sq.leader_id AND src.squad_id=sq.id,
 EXISTS (SELECT FROM comment signal WHERE signal.issue_id=i.id AND signal.workspace_id=i.workspace_id
 AND signal.source_task_id=$5 AND signal.author_type='system' AND signal.type=$6 AND signal.deleted_at IS NULL
 AND (signal.id=src.trigger_comment_id OR signal.id=ANY(src.coalesced_comment_ids)))
 FROM issue i JOIN squad sq ON sq.id=i.assignee_id AND i.assignee_type='squad' AND sq.workspace_id=i.workspace_id
 JOIN comment c ON c.issue_id=i.id AND c.id=$3 AND c.author_type='agent' AND c.deleted_at IS NULL
 JOIN agent_task_queue src ON src.id=c.source_task_id AND src.agent_id=c.author_id AND src.issue_id=i.id
 WHERE i.workspace_id=$1 AND i.id=$2 AND sq.id=$4`, ws, d.IssueID, task.TriggerCommentID, task.UsageSquadID, d.State.LastDirectTask, delegatedFailureRecoveryCommentType).Scan(&leader, &linked)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			if leader {
				if !linked || d.State.Squad != task.UsageSquadID || d.Phase == "deliver" || d.Phase != d.State.RoleKey || task.AgentID != d.State.Agent || d.TaskID.Valid {
					return nil, ErrDemandConflict
				}
				memberHandoff = true
			}
		}
		handoffSquad := task.UsageSquadID
		if !handoffSquad.Valid && (d.Phase == "developer" || d.Phase == "senior") && task.TriggerCommentID.Valid {
			handoffSquad = d.State.Squad
		}
		if !source.Valid && !task.IsLeaderTask && !task.ChatSessionID.Valid && d.Status == "ready" && handoffSquad.Valid {
			// Identify the handoff by its source. claimDirect checks the current
			// agent binding, so losing it cannot turn the handoff into a discussion.
			err = tx.QueryRow(ctx, `SELECT EXISTS(
 SELECT FROM issue i JOIN squad sq ON sq.id=i.assignee_id AND sq.workspace_id=i.workspace_id
 JOIN resource_binding sb ON sb.workspace_id=sq.workspace_id AND sb.subscription_id=$3 AND sb.kind='squad' AND sb.object_id=sq.id AND NOT sb.withdrawn
 JOIN comment c ON c.id=$5 AND c.issue_id=i.id AND c.author_type='agent' AND c.deleted_at IS NULL
 JOIN agent_task_queue src ON src.id=c.source_task_id AND src.agent_id=c.author_id AND src.issue_id=i.id
 WHERE i.workspace_id=$1 AND i.id=$2 AND i.assignee_type='squad' AND i.assignee_id=$4
 AND ((src.id=$6 AND NOT $7::boolean) OR (sq.leader_id=c.author_id AND src.is_leader_task AND COALESCE(src.usage_squad_id,src.squad_id)=sq.id)))`, ws, d.IssueID, d.SubscriptionID, handoffSquad, task.TriggerCommentID, d.State.LastDirectTask, d.State.Blocks == 2 && d.State.Previous == "review").Scan(&memberHandoff)
			if err != nil {
				return nil, err
			}
		}
		if !memberHandoff && !source.Valid && !handoff && !d.TaskID.Valid {
			if _, err = d.assignedUI(ctx, tx, task); err != nil {
				return nil, err
			}
		}
		if memberHandoff || task.ID == d.TaskID || (source.Valid && source == d.State.LastDirectTask) ||
			(!source.Valid && handoff && d.Status != "released") {
			return d.claimDirect(ctx, tx, task, daemonID, slices.Contains(capabilities, protocol.ConfirmationCapability))
		}
		if marker.Key != "" {
			return nil, ErrDemandConflict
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
