package service

import (
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"slices"
	"strings"
)

func (d *demandRecord) checklist(plan *protocol.ManualPlan) error {
	m, review := d.State.Manual, d.State.Review
	if plan == nil || m == nil || review == nil || review.Verdict != "PASS" || len(plan.Paths) == 0 || plan.Tree != review.Tree || plan.SpecDigest != review.SpecDigest || plan.RunID != util.UUIDToString(d.RunID) {
		return ErrDemandInvalid
	}
	covered := map[string]bool{}
	ids, groups, seen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, p := range plan.Paths {
		if p.Attachment != "" || p.SourceRound != 0 || p.ID == "" || p.Name == "" || groups[p.ID] || len(p.Steps) == 0 || len(p.Assertions) == 0 {
			return ErrDemandInvalid
		}
		groups[p.ID] = true
		earlier := map[string]bool{}
		for _, a := range p.Assertions {
			key := manualHash([]any{p.Precondition, p.Steps, a.Expected})
			if a.ID == "" || ids[a.ID] || seen[key] || strings.TrimSpace(a.Expected) == "" || len(a.Sources) == 0 || len(a.AttachmentIDs) > 0 || a.Result != "" || a.Actual != "" {
				return ErrDemandInvalid
			}
			for _, s := range a.Sources {
				covered[s] = true
				required, known := review.Criteria[s]
				if !known || strings.TrimSpace(s) == "" || required && a.Required != nil && !*a.Required {
					return ErrDemandInvalid
				}
			}
			for _, dep := range a.Depends {
				if !earlier[dep] {
					return ErrDemandInvalid
				}
			}
			earlier[a.ID] = true
			ids[a.ID] = true
			seen[key] = true
		}
	}
	if len(covered) != len(review.Criteria) || len(covered) == 0 {
		return ErrDemandInvalid
	}
	specChanged := m.Repairing && m.SpecDigest != review.SpecDigest
	if m.Repairing && !specChanged {
		for _, old := range m.Paths {
			if !groups[old.ID] {
				return ErrDemandInvalid
			}
			for _, a := range old.Assertions {
				if !ids[a.ID] {
					return ErrDemandInvalid
				}
			}
		}
	}
	for _, id := range review.Impact {
		if !groups[id] {
			review.Basis = ""
		}
	}
	m.Pending = nil
	for i, p := range plan.Paths {
		keep := false
		if m.Repairing && !specChanged && len(review.Impact) > 0 && review.Basis != "" && !slices.Contains(review.Impact, p.ID) {
			for _, old := range m.Paths {
				if old.ID != p.ID || counts(old)[1] > 0 {
					continue
				}
				clean := old
				clean.Attachment = ""
				clean.SourceRound = 0
				clean.Assertions = append([]protocol.ManualAssertion(nil), old.Assertions...)
				for j := range clean.Assertions {
					clean.Assertions[j].Result = ""
					clean.Assertions[j].Actual = ""
					clean.Assertions[j].AttachmentIDs = nil
				}
				if manualHash(clean) == manualHash(p) {
					keep = true
					plan.Paths[i] = old
				}
			}
		}
		if !keep {
			m.Pending = append(m.Pending, p.ID)
		}
	}
	if len(m.Pending) == 0 {
		return ErrDemandConflict
	}
	m.Reason = ""
	if m.Repairing && review.Basis == "" {
		m.Reason = "无法确认影响范围，请复验全部路径。"
	}
	m.SpecDigest = review.SpecDigest
	m.Paths = plan.Paths
	m.Repairing = false
	m.Stage = "environment"
	m.Service = false
	m.Draft = nil
	m.DraftRevision = 0
	m.FinalAction = ""
	m.Round++
	m.Digest = manualHash(plan)
	m.ReportDigest = ""
	m.Summary = nil
	d.Status = "verifying"
	return nil
}
func (m *manualSession) respond(r DemandRequest) error {
	if r.Digest != m.Digest || m.Round != r.Round {
		return ErrDemandConflict
	}
	switch m.Stage {
	case "environment", "paused":
		switch r.Choice {
		case "pause":
			m.Stage = "paused"
		case "environment":
			m.Service = true
			if r.Note == "connected" {
				m.Stage = "path"
			} else if r.Note != "started" {
				return ErrDemandInvalid
			} else {
				m.Stage = "environment"
			}
		default:
			return ErrDemandInvalid
		}
	case "path":
		if r.Choice == "pause" {
			m.Stage = "paused"
			return nil
		}
		if len(m.Pending) == 0 || r.PathID != m.Pending[0] {
			return ErrDemandConflict
		}
		for i, p := range m.Paths {
			if p.ID == r.PathID {
				if len(r.Attachment) > 2048 || len(r.Note) > 8192 {
					return ErrDemandInvalid
				}
				if err := settlePath(&m.Paths[i], r.Choice, r.Note); err != nil {
					return err
				}
				m.Paths[i].Attachment = strings.TrimSpace(r.Attachment)
				m.Paths[i].SourceRound = m.Round
				m.Pending = m.Pending[1:]
				if len(m.Pending) == 0 {
					m.Stage = "report"
				}
				return nil
			}
		}
		return ErrDemandInvalid
	default:
		return ErrDemandInvalid
	}
	return nil
}
