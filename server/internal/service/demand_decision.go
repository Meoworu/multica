package service

import (
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"slices"
	"strings"
)

func (d *demandRecord) decide(actor pgtype.UUID, r DemandRequest) (bool, error) {
	s := &d.State
	if materialAction(r.Choice) {
		return d.decideMaterials(actor, r)
	}
	if s.Materials != nil && (r.Choice == "replace_tech_doc" || r.Choice == "withdraw_tech_doc") {
		return false, ErrDemandConflict
	}
	if s.Materials != nil && d.Phase == "materials" && r.Choice == "answer" &&
		(s.Materials.Question == nil || s.Materials.Wait == nil || s.Materials.Wait.Reason != "feishu-account" || !slices.Contains(s.Materials.Question.AvailableActions, "answer")) {
		return false, ErrDemandConflict
	}
	m := s.Manual
	if r.Choice == "replace_tech_doc" || r.Choice == "withdraw_tech_doc" {
		return d.changeTechnicalSource(actor, r)
	}
	if r.Choice == "answer" {
		if actor != d.ActorID || d.Status != "awaiting_user" || s.Question == "" || (!questionPhase(d.Phase) && !(choicePhase(d.Phase) && s.Confirmation != nil && len(s.Confirmation.Questions) > 0)) || s.QuestionID == "" || r.QuestionID != s.QuestionID || !safeDemandText(r.Note) || r.Development != nil {
			return false, ErrDemandInvalid
		}
		if s.FeishuQuestion && !protocol.ValidFeishuUser(strings.TrimSpace(r.Note)) {
			return false, ErrDemandInvalid
		}
		s.Answer = r.Note
		s.Question = ""
		d.Status = "preparing"
		return true, nil
	}
	if actor != d.ActorID || !d.RunID.Valid || r.RunID != util.UUIDToString(d.RunID) || r.Head != s.Head || r.CandidateTree != s.CandidateTree || !demandSHA.MatchString(r.CandidateTree) || s.Review == nil || s.Review.Verdict != "PASS" || s.Review.Tree != r.CandidateTree || s.Review.Head != r.Head || m == nil || m.Round != r.Round {
		return false, ErrDemandConflict
	}
	if s.Interaction && m.Stage == "path" {
		if d.Status != "verifying" || s.Review.SpecDigest != m.SpecDigest {
			return false, ErrDemandConflict
		}
		if err := m.batch(r); err != nil {
			return false, err
		}
		if m.Stage == "report" {
			d.Status = "awaiting_user"
		}
		return false, nil
	}
	if m.Stage == "deferred" && d.Status == "deferred" && r.Choice == "start_manual" {
		m.Stage = "collecting"
		d.Status = "preparing"
		return true, nil
	}
	switch m.Stage {
	case "choice":
		if d.Status != "awaiting_user" {
			return false, ErrDemandConflict
		}
		switch r.Choice {
		case "defer_self_test":
			m.Stage = "deferred"
			d.Status = "deferred"
			return false, nil
		case "start_manual":
			m.Stage = "collecting"
			d.Status = "preparing"
			return true, nil
		}
	case "environment", "paused", "path":
		if err := m.respond(r); err != nil {
			return false, err
		}
		if m.Stage == "report" {
			d.Status = "awaiting_user"
		}
		return false, nil
	case "report":
		if m.ReportDigest == "" || r.ReportDigest != m.ReportDigest || len(m.Pending) > 0 || len(m.Paths) == 0 {
			return false, ErrDemandConflict
		}
		if d.Status == "blocked" && s.Approval != nil {
			if s.Approval.ReportDigest != r.ReportDigest {
				return false, ErrDemandConflict
			}
			switch r.Choice {
			case "retry_commit":
				if d.BlockedReason != "commit_failed" {
					return false, ErrDemandConflict
				}
				s.Approval.VerifyOnly = false
			case "verify_commit":
				s.Approval.VerifyOnly = true
			default:
				return false, ErrDemandConflict
			}
			d.Status = "delivering"
			d.BlockedReason = ""
			return true, nil
		}
		if d.Status != "awaiting_user" {
			return false, ErrDemandConflict
		}
		failures := []protocol.ManualPath{}
		eligible := map[string]bool{}
		allow := true
		for _, p := range m.Paths {
			failed := false
			for _, a := range p.Assertions {
				if a.Result != "passed" {
					eligible[p.ID] = true
					if a.Result == "" || a.Required == nil || *a.Required {
						allow = false
					}
				}
				if a.Result == "failed" {
					if a.Actual == "" {
						return false, ErrDemandInvalid
					}
					failed = true
					allow = false
				}
			}
			if failed {
				failures = append(failures, p)
			}
		}
		switch r.Choice {
		case "record_only":
			if m.Recorded {
				return false, ErrDemandConflict
			}
			m.Recorded = true
			return false, nil
		case "resume_report":
			if !m.Recorded {
				return false, ErrDemandConflict
			}
			m.Recorded = false
			return false, nil
		case "repair":
			if len(failures) == 0 {
				return false, ErrDemandInvalid
			}
			data, _ := json.Marshal(failures)
			m.Feedback = string(data)
			m.Repairing = true
			m.Stage = "repair"
			s.Review = nil
			d.Status = "preparing"
			return true, nil
		case "retest":
			if len(r.Selected) == 0 {
				return false, ErrDemandInvalid
			}
			for _, id := range r.Selected {
				if !eligible[id] {
					return false, ErrDemandInvalid
				}
				delete(eligible, id)
			}
			m.Pending = slices.Clone(r.Selected)
			m.Draft = nil
			m.DraftRevision = 0
			m.Round++
			m.Stage = "path"
			m.ReportDigest = ""
			m.Summary = nil
			d.Status = "verifying"
			return false, nil
		case "accept_commit":
			if !allow || m.SpecDigest != s.Review.SpecDigest || m.Recorded {
				return false, ErrDemandForbidden
			}
			d.Phase = "deliver"
			d.Status = "delivering"
			s.Approval = &protocol.DemandApproval{ActorID: util.UUIDToString(actor), Choice: "approve", CandidateTree: r.CandidateTree, Head: r.Head, Acceptance: "manual", ReportDigest: m.ReportDigest, SpecDigest: s.Review.SpecDigest, BaselineDigest: s.Review.BaselineDigest, DesignDigest: s.Review.DesignDigest}
			return true, nil
		}
	}
	return false, ErrDemandInvalid
}
