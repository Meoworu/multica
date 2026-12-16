package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *demandRecord) runnable() bool {
	if d.TaskID.Valid {
		return false
	}
	switch d.Status {
	case "preparing", "ready", "active", "delivering", "archiving", "archived":
		return true
	}
	return false
}

func (route demandRoute) role(d *demandRecord) (ResourceObject, error) {
	w := route.Flow
	name := ""
	switch d.Phase {
	case "prepare", "materials":
		name = w.Preparation[0]
	case "specify":
		name = w.Preparation[1]
	case "plan", "tasks":
		name = w.Preparation[2]
	default:
		if w.PreviewOnly {
			return ResourceObject{}, ErrDemandForbidden
		}
		switch d.Phase {
		case "implement", "sync_docs", "changed_lines", "deliver", "archive", "release":
			name = w.InitialDeveloper
			if d.State.ReviewBlocks >= w.Blocked.After {
				name = w.Blocked.Assign
			}
		case "review":
			name = w.Reviewer
		case "manual", "automation":
			name = w.Pass[d.Phase]
		}
	}
	obj, ok := route.Agents[name]
	if !ok || !obj.ID.Valid || obj.Key == "" {
		return obj, ErrDemandConflict
	}
	return obj, nil
}

// A deferred queue entry and its owner are committed together. Only notify
// after commit. This avoids a window where an ordinary run could claim it.
func (s *TaskService) dispatchDemand(ctx context.Context, tx pgx.Tx, d *demandRecord, preview bool) (db.AgentTaskQueue, error) {
	var zero db.AgentTaskQueue
	route, err := loadDemandRoute(ctx, tx, d, preview)
	if err != nil {
		return zero, err
	}
	agent, err := route.role(d)
	if err != nil {
		return zero, err
	}
	if err = route.checkRuntime(ctx, tx, d, agent); err != nil {
		return zero, err
	}
	issue, err := db.New(tx).GetIssue(ctx, d.IssueID)
	if err != nil {
		return zero, err
	}
	if issue.WorkspaceID != d.WorkspaceID || issue.ProjectID != d.ProjectID || issue.Status == "cancelled" || issue.Status == "done" {
		return zero, ErrDemandConflict
	}
	issue.AssigneeID = agent.ID
	issue.AssigneeType = pgtype.Text{String: "agent", Valid: true}
	note := fmt.Sprintf("Demand %s, PMO %s. Execute only phase %s in the assigned workspace (role %s).", util.UUIDToString(d.ID), d.PMO, d.Phase, agent.Key)
	task, err := s.enqueueIssueTaskWithAdmission(ctx, issue, pgtype.UUID{}, nil, true, note, d.ActorID, pgtype.UUID{}, pgtype.Timestamptz{}, OriginDerived, false, true, func(p db.CreateAgentTaskParams) (db.AgentTaskQueue, error) {
		p.FireAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
		p.UsageSquadID = route.Squad
		p.FreshRerun = pgtype.Bool{Bool: true, Valid: true}
		q := db.New(tx)
		t, err := q.CreateAgentTask(ctx, p)
		if err != nil {
			return zero, err
		}
		var target struct {
			Local struct {
				ID       string
				DaemonID string `json:"daemon_id"`
			} `json:"local_target"`
		}
		if json.Unmarshal(t.Context, &target) != nil || target.Local.ID != util.UUIDToString(d.ResourceID) || target.Local.DaemonID != d.DaemonID {
			return zero, fmt.Errorf("%w: daemon_mismatch", ErrDemandConflict)
		}
		return t, q.AcknowledgeIssueBlockerRelease(ctx, t.ID)
	})
	if err != nil {
		return zero, err
	}
	d.TaskID = task.ID
	d.State.RoleKey = agent.Key
	d.State.Claimed = false
	return task, nil
}

func (s *TaskService) ClaimDemand(ctx context.Context, ws pgtype.UUID, task db.AgentTaskQueue, daemonID string, caps []string, preview bool) (*protocol.DemandContext, error) {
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
	if d.Status == "released" {
		return nil, nil
	}
	if d.TaskID != task.ID || d.Status == "cancelled_retained" || d.Status == "blocked" || d.State.Claimed {
		return nil, ErrDemandConflict
	}
	deny := func(reason string) (*protocol.DemandContext, error) {
		d.block(reason)
		if e := d.save(ctx, tx); e != nil {
			return nil, e
		}
		if e := tx.Commit(ctx); e != nil {
			return nil, e
		}
		return nil, fmt.Errorf("%w: %s", ErrDemandConflict, reason)
	}
	if d.DaemonID != daemonID {
		return deny("daemon_mismatch")
	}
	var valid bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM resource_execution e JOIN resource_pin p ON e.workspace_id=p.workspace_id AND e.cycle_id=p.cycle_id JOIN resource_cycle c ON c.workspace_id=p.workspace_id AND c.id=p.cycle_id JOIN issue i ON i.workspace_id=c.workspace_id AND i.id=c.issue_id WHERE e.workspace_id=$1 AND e.task_id=$2 AND p.cycle_id=$3 AND p.snapshot_id=$4 AND p.subscription_id=$5 AND c.closed_at IS NULL AND i.id=$6 AND i.project_id=$7)`, ws, task.ID, d.CycleID, d.SnapshotID, d.SubscriptionID, d.IssueID, d.ProjectID).Scan(&valid)
	if err != nil {
		return nil, err
	}
	if !valid {
		return deny("snapshot_unavailable")
	}
	route, err := loadDemandRoute(ctx, tx, d, preview)
	if err != nil {
		return deny("snapshot_unavailable")
	}
	role, err := route.role(d)
	if err != nil || role.ID != task.AgentID || role.Key != d.State.RoleKey {
		return deny("role_mismatch")
	}
	if d.Phase == "release" && !d.archiveVerified(ctx, tx, demandEvidence{ManifestDigest: d.State.Manifest, FileCount: d.State.FileCount}) {
		return deny("archive_failed")
	}
	if err = route.checkRuntime(ctx, tx, d, role); err != nil {
		return deny("runtime_unavailable")
	}
	for _, cap := range route.Flow.RequiredCapabilities {
		if !slices.Contains(caps, cap) {
			return deny("capability_missing_" + cap)
		}
	}
	d.Epoch++
	d.State.Claimed = true
	d.State.ClaimRevision = d.Revision + 1
	if d.Status == "ready" {
		d.Status = "active"
	}
	if d.Phase == "deliver" {
		if d.State.Approval == nil {
			return deny("approval_missing")
		}
		if err = d.markAction(ctx, tx, "running"); err != nil {
			return nil, err
		}
	}
	if err = d.save(ctx, tx); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	command := protocol.DemandExecute
	switch d.Phase {
	case "prepare", "deliver", "archive", "release":
		command = d.Phase
	}
	return &protocol.DemandContext{
		Version: protocol.DemandVersion, Command: command, DemandID: util.UUIDToString(d.ID), WorkspaceID: util.UUIDToString(ws), IssueID: util.UUIDToString(d.IssueID), ProjectID: util.UUIDToString(d.ProjectID), ResourceID: util.UUIDToString(d.ResourceID), DaemonID: d.DaemonID, TaskID: util.UUIDToString(d.TaskID), SnapshotID: util.UUIDToString(d.SnapshotID), WorkflowVersion: d.WorkflowVersion, PMO: d.PMO, Branch: d.Branch, Remote: d.Remote, BaseSHA: d.BaseSHA, Epoch: d.Epoch, Revision: d.Revision, Phase: d.Phase, RoleKey: d.State.RoleKey, Round: d.Round, Attempt: d.Attempt, RunID: util.UUIDToString(d.RunID), FeatureRel: d.FeatureRel, Preview: d.Preview, Approval: d.State.Approval,
	}, nil
}
