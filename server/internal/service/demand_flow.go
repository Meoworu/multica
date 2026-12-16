package service

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *demandRecord) advance(phase, status string) {
	d.State.Previous = d.Phase
	d.Phase = phase
	d.Status = status
	d.State.NeedInput = false
	d.State.Recovering = false
	d.Attempt = 1
}

func (d *demandRecord) block(reason string) {
	if d.Status != "blocked" && d.Status != "cancelled_retained" {
		d.ResumeStatus = d.Status
	}
	d.Status = "blocked"
	d.BlockedReason = reason
}

func (d *demandRecord) invalidate() {
	s := &d.State
	s.Approval = nil
	s.OriginalApproval = nil
	s.CandidateTree = ""
	s.Head = ""
	s.ReportDigest = ""
	s.FinalDigest = ""
	s.PublishScope = ""
	s.History = nil
	s.Acceptance = ""
	s.AcceptanceResult = ""
	s.ReconfirmedCommit = ""
}

func (d *demandRecord) register(r protocol.DemandReport) error {
	if r.RunID == "" && r.FeatureRel == "" {
		return nil
	}
	id, err := util.ParseUUID(r.RunID)
	if err != nil || util.UUIDToString(id) != r.RunID || !validDemandRef(r.FeatureRel) || strings.Count(r.FeatureRel, "/") != 1 || (r.FeatureRel != "specs/"+d.PMO && !strings.HasPrefix(r.FeatureRel, "specs/"+d.PMO+"-")) {
		return ErrDemandConflict
	}
	if d.RunID.Valid {
		if d.RunID != id || d.FeatureRel != r.FeatureRel {
			return ErrDemandConflict
		}
	} else if d.Phase != "materials" {
		return ErrDemandConflict
	}
	d.RunID = id
	d.FeatureRel = r.FeatureRel
	return nil
}

func (d *demandRecord) complete(w ResourceWorkflow, r protocol.DemandReport, e demandEvidence) error {
	if d.Phase != "prepare" && !d.RunID.Valid && !e.NeedsInput {
		return fmt.Errorf("%w: run_conflict", ErrDemandConflict)
	}
	s := &d.State
	if e.NeedsInput {
		if d.Phase == "deliver" || d.Phase == "archive" || d.Phase == "release" || d.Phase == "prepare" {
			return ErrDemandConflict
		}
		d.Status = "awaiting_user"
		s.NeedInput = true
		return nil
	}
	switch d.Phase {
	case "prepare":
		if !demandSHA.MatchString(r.BaseSHA) || !filepath.IsAbs(e.Worktree) || filepath.Clean(e.Worktree) != e.Worktree {
			return ErrDemandConflict
		}
		s.Worktree = e.Worktree
		d.BaseSHA = r.BaseSHA
		d.advance("materials", "ready")
	case "materials":
		d.advance("specify", "active")
	case "specify":
		d.advance("plan", "active")
	case "plan":
		d.advance("tasks", "active")
	case "tasks":
		if d.Preview {
			d.advance("preview_complete", "awaiting_user")
		} else {
			d.advance("implementation", "awaiting_user")
		}
	case "implement":
		d.advance("sync_docs", "active")
	case "sync_docs":
		d.advance("changed_lines", "active")
	case "changed_lines":
		d.advance("review", "active")
	case "review":
		if s.ReconfirmedCommit != "" && e.Head != s.ReconfirmedCommit {
			return ErrDemandConflict
		}
		if !demandSHA.MatchString(e.CandidateTree) || !demandSHA.MatchString(e.Head) || !demandDigest.MatchString(e.ReportDigest) {
			return ErrDemandInvalid
		}
		if e.ReviewResult == "blocked" {
			s.ReviewBlocks++
			if d.Round >= w.MaxReviewRounds {
				d.block("review_limit")
				return nil
			}
			d.invalidate()
			d.Round++
			d.advance("implement", "active")
			return nil
		}
		if e.ReviewResult != "pass" {
			return ErrDemandInvalid
		}
		s.ReviewBlocks = 0
		s.CandidateTree = e.CandidateTree
		s.Head = e.Head
		s.ReportDigest = e.ReportDigest
		d.advance("acceptance", "awaiting_user")
	case "manual", "automation":
		if e.CandidateTree != s.CandidateTree || e.Head != s.Head || !demandDigest.MatchString(e.ReportDigest) {
			return ErrDemandConflict
		}
		switch e.AcceptanceResult {
		case "passed":
			if !demandDigest.MatchString(e.FinalDigest) || !demandDigest.MatchString(e.PublishScope) || e.History == nil {
				return ErrDemandInvalid
			}
			for _, h := range e.History {
				if !demandSHA.MatchString(h.SHA) || h.Author == "" || h.Title == "" {
					return ErrDemandInvalid
				}
			}
		case "failed":
		default:
			return ErrDemandInvalid
		}
		s.AcceptanceResult = e.AcceptanceResult
		s.ReportDigest = e.ReportDigest
		s.FinalDigest = e.FinalDigest
		s.PublishScope = e.PublishScope
		s.History = e.History
		d.advance("confirm", "awaiting_user")
	case "deliver":
		if !d.verifyReceipt(e.Receipt) {
			return ErrDemandConflict
		}
		s.Receipt = e.Receipt
		d.advance("archive", "archiving")
	case "archive":
		s.Manifest = e.ManifestDigest
		s.FileCount = e.FileCount
		d.advance("release", "archived")
	case "release":
		d.advance("released", "released")
	default:
		return ErrDemandConflict
	}
	return nil
}

func (d *demandRecord) finishAttempt() {
	d.TaskID = pgtype.UUID{}
	d.State.Claimed = false
	d.State.Recovering = false
}
