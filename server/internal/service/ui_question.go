package service

import (
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/attribution"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func validUIAction(u *protocol.UISession, a protocol.UIAction) bool {
	if u == nil || u.Prompt == nil || u.ID != a.Session || u.Round != a.Round || strings.TrimSpace(a.ReplyID) == "" || len(a.ReplyID) > 128 {
		return false
	}
	p := u.Prompt
	if p.Step != a.Step || p.Report != a.Report || !slices.Contains(p.Actions, a.Action) {
		return false
	}
	if a.Step != "selection" && len(a.Cases) > 0 {
		return false
	}
	switch a.Step {
	case "login-confirmation":
		return a.Action == "login"
	case "selection":
		if a.Action != "select" || len(a.Cases) == 0 {
			return false
		}
		seen := map[string]bool{}
		for _, id := range a.Cases {
			if seen[id] || p.Cases[id] == "" {
				return false
			}
			seen[id] = true
		}
		return true
	case "report":
		return len(p.Report) == 64 && slices.Contains([]string{"ack", "manual", "retry", "repair", "accept"}, a.Action)
	}
	return false
}

func (d *demandRecord) startUI(r DemandRequest) (bool, error) {
	s := &d.State
	if r.FinalAction != "" || len(r.Paths) > 0 || r.UI != nil || !s.Interaction || s.UI != nil || s.Manual == nil || !slices.Contains([]string{"choice", "deferred"}, s.Manual.Stage) || s.Review == nil || s.Review.Verdict != "PASS" || s.Review.Tree != r.CandidateTree || s.CandidateTree != r.CandidateTree || r.Head != s.Head || s.Review.Head != s.Head || r.Round != s.Manual.Round || !slices.Contains([]string{"awaiting_user", "deferred"}, d.Status) {
		return false, ErrDemandConflict
	}
	s.UI = &protocol.UISession{ID: dbid.NewV7().String(), Round: 1, Candidate: s.CandidateTree}
	d.Status = "preparing"
	return true, nil
}

func (d *demandRecord) acceptUI(p *protocol.UIPrompt) error {
	s := &d.State
	u := s.UI
	if u == nil || u.Candidate != s.CandidateTree || s.Manual == nil || s.Review == nil || s.Review.Verdict != "PASS" || s.Review.Tree != u.Candidate {
		return ErrDemandConflict
	}
	if p == nil {
		if u.Action == nil || u.Action.Step != "report" || u.Action.Action == "retry" {
			return ErrDemandConflict
		}
		s.UI = nil
		d.Phase = "review"
		d.Status = "awaiting_user"
		if s.Manual.Stage == "deferred" {
			d.Status = "deferred"
		}
		return nil
	}
	if len(p.ID) != 32 || len(p.Scope) != 64 || !demandSHA.MatchString(p.Scope) || !safeDemandText(p.Device) || len(p.Lines) == 0 || len(p.Lines) > 1000 || len(p.Actions) == 0 {
		return ErrDemandInvalid
	}
	for _, line := range p.Lines {
		if line != "" && !safeDemandText(line) {
			return ErrDemandInvalid
		}
	}
	if u.Prompt != nil && u.Prompt.Device != p.Device {
		return ErrDemandConflict
	}
	switch p.Step {
	case "login-confirmation":
		if !slices.Equal(p.Actions, []string{"login"}) || u.Action != nil && u.Action.Action != "retry" {
			return ErrDemandInvalid
		}
	case "selection":
		if !slices.Equal(p.Actions, []string{"select"}) || len(p.Cases) == 0 || u.Action == nil || !slices.Contains([]string{"login", "retry"}, u.Action.Action) {
			return ErrDemandInvalid
		}
		for id, label := range p.Cases {
			if !safeDemandText(id) || !safeDemandText(label) {
				return ErrDemandInvalid
			}
		}
	case "report":
		if len(p.Report) != 64 || !demandSHA.MatchString(p.Report) || u.Action == nil || !slices.Contains([]string{"select", "login", "retry"}, u.Action.Action) {
			return ErrDemandInvalid
		}
		if u.Independent {
			p.Actions = slices.DeleteFunc(p.Actions, func(a string) bool { return a == "manual" || a == "repair" })
			if len(p.Actions) == 0 {
				return ErrDemandInvalid
			}
		}
		for _, action := range p.Actions {
			if !slices.Contains([]string{"ack", "manual", "retry", "repair", "accept"}, action) {
				return ErrDemandInvalid
			}
		}
	default:
		return ErrDemandInvalid
	}
	if u.Action != nil && u.Action.Action == "retry" {
		u.Round++
	}
	u.Prompt = p
	u.Action = nil
	d.Status = "awaiting_user"
	return nil
}

func (d *demandRecord) decideUI(ctx context.Context, tx pgx.Tx, r DemandRequest) (bool, error) {
	if d.Phase != "ui-test" || d.Status != "awaiting_user" || r.UI == nil || !validUIAction(d.State.UI, *r.UI) || d.State.CandidateTree != d.State.UI.Candidate {
		return false, ErrDemandConflict
	}
	var current bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM issue_question WHERE workspace_id=$1 AND issue_id=$2 AND demand_id=$3 AND id::text=$4 AND subject_revision=$5 AND status='open' AND kind='ui' AND actor_id=$6)`, d.WorkspaceID, d.IssueID, d.ID, r.QuestionID, d.Revision, d.ActorID).Scan(&current)
	if err != nil {
		return false, err
	}
	if !current {
		return false, ErrDemandConflict
	}
	d.State.UI.Action = r.UI
	d.Status = "preparing"
	return true, nil
}

// Only an assignment made by the initiator can start an independent test.
// A mention, a handoff, a rerun or a copied context cannot authorize it.
func (d *demandRecord) assignedUI(ctx context.Context, tx pgx.Tx, t db.AgentTaskQueue) (bool, error) {
	s := &d.State
	if !s.Interaction || s.UI != nil || d.TaskID.Valid || s.Manual == nil || s.Review == nil ||
		t.IsLeaderTask || t.ChatSessionID.Valid || t.TriggerCommentID.Valid || len(t.CoalescedCommentIds) > 0 ||
		t.RetryOfTaskID.Valid || t.RerunOfTaskID.Valid ||
		t.OriginatorUserID != d.ActorID || t.OriginatorSource.String != string(attribution.SourceDirectHuman) ||
		t.TriggerEvidenceKind.String != string(attribution.EvidenceIssueAssignment) || t.TriggerEvidenceRefID != d.IssueID {
		return false, nil
	}
	var assigned bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM issue i
 JOIN resource_binding b ON b.workspace_id=i.workspace_id AND b.kind='agent' AND b.object_id=i.assignee_id AND b.subscription_id=$4 AND b.package_key='ui-test' AND NOT b.withdrawn
 JOIN demand_workspace d ON d.workspace_id=i.workspace_id AND d.issue_id=i.id AND d.id=$5 AND d.project_id=i.project_id
 JOIN agent_task_queue t ON t.issue_id=i.id AND t.agent_id=i.assignee_id AND t.id=$6 AND t.created_at>=d.updated_at
 WHERE i.workspace_id=$1 AND i.id=$2 AND i.assignee_type='agent' AND i.assignee_id=$3 AND i.status NOT IN ('done','closed','cancelled'))`, d.WorkspaceID, d.IssueID, t.AgentID, d.SubscriptionID, d.ID, t.ID).Scan(&assigned)
	if err != nil || !assigned {
		return false, err
	}
	if _, err = d.startUI(DemandRequest{Head: s.Head, CandidateTree: s.CandidateTree, Round: s.Manual.Round}); err != nil {
		return false, err
	}
	s.UI.Independent = true
	d.TaskID = t.ID
	return true, nil
}
