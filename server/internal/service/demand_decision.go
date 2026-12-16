package service

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type demandHistory struct {
	SHA    string `json:"sha"`
	Author string `json:"author"`
	Title  string `json:"title"`
}

func (d *demandRecord) choose(r DemandRequest) error {
	if d.Status != "awaiting_user" || d.TaskID.Valid || r.Round != d.Round || r.Phase != d.Phase {
		return ErrDemandConflict
	}
	s := &d.State
	if s.NeedInput {
		if r.Choice != "continue" {
			return ErrDemandInvalid
		}
		s.NeedInput = false
		d.Attempt++
		d.Status = "active"
		return nil
	}
	if d.Preview {
		return ErrDemandForbidden
	}
	switch d.Phase {
	case "implementation":
		if r.Choice != "approve" {
			return ErrDemandInvalid
		}
		d.advance("implement", "active")
	case "acceptance":
		if r.Choice != "manual" && r.Choice != "automation" {
			return ErrDemandInvalid
		}
		if r.CandidateTree != s.CandidateTree || r.ReportDigest != s.ReportDigest {
			return ErrDemandConflict
		}
		s.Acceptance = r.Choice
		d.advance(r.Choice, "active")
	case "confirm":
		if r.CandidateTree != s.CandidateTree || r.ReportDigest != s.ReportDigest {
			return ErrDemandConflict
		}
		switch r.Choice {
		case "repair":
			d.invalidate()
			d.Round++
			d.advance("implement", "active")
		case "manual":
			if s.Acceptance != "automation" {
				return ErrDemandInvalid
			}
			s.Acceptance = "manual"
			s.AcceptanceResult = ""
			s.FinalDigest = ""
			s.History = nil
			s.PublishScope = ""
			d.advance("manual", "active")
		case "approve":
			if s.AcceptanceResult != "passed" || r.Head != s.Head || r.FinalDigest != s.FinalDigest || r.PublishScope != s.PublishScope || !demandDigest.MatchString(s.PublishScope) || s.History == nil || len(s.History) > 0 && !r.IncludeHistory {
				return ErrDemandConflict
			}
			if s.ReconfirmedCommit != "" {
				if s.OriginalApproval == nil || s.Head != s.ReconfirmedCommit {
					return ErrDemandConflict
				}
				a := *s.OriginalApproval
				a.ReconfirmedCommit = s.ReconfirmedCommit
				s.Approval = &a
			} else {
				s.Approval = &protocol.DemandApproval{ActorID: util.UUIDToString(d.ActorID), Choice: r.Choice, CandidateTree: s.CandidateTree, Head: s.Head, ReportDigest: s.ReportDigest, FinalDigest: s.FinalDigest, PublishScope: s.PublishScope, IncludeHistory: r.IncludeHistory, Acceptance: s.Acceptance}
			}
			d.advance("deliver", "delivering")
		default:
			return ErrDemandInvalid
		}
	default:
		return ErrDemandConflict
	}
	return nil
}

func (d *demandRecord) decide(ctx context.Context, tx pgx.Tx, r DemandRequest) error {
	if err := d.choose(r); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO demand_decision(workspace_id,demand_id,issue_id,run_id,phase,round,candidate_tree,report_digest,actor_id,choice,publish_scope,include_history) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`, d.WorkspaceID, d.ID, d.IssueID, d.RunID, r.Phase, r.Round, r.CandidateTree, r.ReportDigest, d.ActorID, r.Choice, r.PublishScope, r.IncludeHistory)
	if err == nil && d.Phase == "deliver" {
		err = d.markAction(ctx, tx, "pending")
	}
	return err
}
