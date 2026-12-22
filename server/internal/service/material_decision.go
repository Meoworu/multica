package service

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func materialAction(choice string) bool {
	return slices.Contains([]string{"retry_ui", "confirm_materials", "supplement_materials", "recheck_auth", "resend_auth", "recheck_ui", "recheck_conflict"}, choice)
}

func normalizeMaterialSource(s protocol.MaterialSource) (protocol.MaterialSource, error) {
	s.URL = strings.TrimSpace(s.URL)
	if s.ID == "" || len(s.ID) > 128 || !safeDemandText(s.ID) {
		return s, ErrDemandInvalid
	}
	switch s.Type {
	case "prd", "tech-doc":
		if s.URL == "" || !validTechnicalSource(s.URL) || s.SourcePMO != "" || s.FigmaKey != "" {
			return s, ErrDemandInvalid
		}
	case "ui":
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || u.Host != "zhuque.corp.qunar.com" || u.User != nil || u.Fragment != "" || u.Path != "/jarvis/control/figma/check" || !safeDemandText(s.URL) {
			return s, ErrDemandInvalid
		}
		q := u.Query()
		if len(q["pmo"]) != 1 || len(q["figmaKey"]) != 1 || !demandPMO.MatchString(q.Get("pmo")) || q.Get("figmaKey") == "" || len(q) != 2 {
			return s, ErrDemandInvalid
		}
		for _, r := range q.Get("figmaKey") {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				return s, ErrDemandInvalid
			}
		}
		if s.SourcePMO != "" && s.SourcePMO != q.Get("pmo") || s.FigmaKey != "" && s.FigmaKey != q.Get("figmaKey") {
			return s, ErrDemandInvalid
		}
		s.SourcePMO, s.FigmaKey = q.Get("pmo"), q.Get("figmaKey")
	default:
		return s, ErrDemandInvalid
	}
	return s, nil
}

func (d *demandRecord) decideMaterials(actor pgtype.UUID, r DemandRequest) (bool, error) {
	m := d.State.Materials
	if m == nil || m.Version != 2 || actor != d.ActorID {
		return false, ErrDemandForbidden
	}
	if m.HandedOff || d.Phase != "materials" {
		return false, fmt.Errorf("%w: materials are frozen; start a new demand", ErrDemandConflict)
	}
	q := m.Question
	if d.Status != "awaiting_user" || q == nil || q.QuestionID != r.QuestionID || r.ReplyID == "" ||
		r.ExpectedSourceRevision != m.Input.SourceRevision || q.SourceRevision != m.Input.SourceRevision ||
		q.TaskID != m.Input.TaskID || q.RunID != m.Input.RunID || !slices.Contains(q.AvailableActions, r.Choice) {
		return false, ErrDemandConflict
	}
	if r.UIDisposition != "" && (!d.State.Interaction || r.Choice != "confirm_materials") {
		return false, ErrDemandInvalid
	}
	switch r.Choice {
	case "retry_ui":
		if !d.State.Interaction || m.Basis == nil || !m.Basis.CanRetryUI() {
			return false, ErrDemandConflict
		}
		m.Input.RetryUI = true
		m.Input.SourceRevision++
		d.State.SourceRevision = m.Input.SourceRevision
		m.Basis = nil
	case "confirm_materials":
		b := m.Basis
		if q.Kind != "materials-review" || b == nil || !b.HasBasis || b.BasisDigest != r.BasisDigest || q.BasisDigest != b.BasisDigest ||
			b.TaskID != m.Input.TaskID || b.RunID != m.Input.RunID || b.SourceRevision != m.Input.SourceRevision {
			return false, ErrDemandConflict
		}
		if d.State.Interaction && (b.HasUI() && r.UIDisposition != "" || !b.HasUI() && r.UIDisposition != "none" && r.UIDisposition != "unknown") {
			return false, ErrDemandInvalid
		}
		m.Approval = &protocol.MaterialApproval{UIDisposition: r.UIDisposition, DecisionID: util.UUIDToString(dbid.NewV7()), QuestionID: q.QuestionID, ActorID: util.UUIDToString(actor), ConfirmedAt: time.Now().UTC().Format(time.RFC3339Nano), TaskID: b.TaskID, RunID: b.RunID, SourceRevision: b.SourceRevision, BasisDigest: b.BasisDigest, Decision: "confirmed"}
	case "supplement_materials":
		next := m.Input
		next.Sources = append([]protocol.MaterialSource{}, m.Input.Sources...)
		if r.RequirementText != nil {
			text := strings.TrimSpace(*r.RequirementText)
			if text != "" && !safeDemandText(text) {
				return false, ErrDemandInvalid
			}
			switch r.TextOperation {
			case "", "append":
				if text != "" {
					if next.RequirementText != "" {
						next.RequirementText += "\n\n"
					}
					next.RequirementText += text
				}
			case "replace":
				next.RequirementText = text
			case "remove":
				if text != "" {
					return false, ErrDemandInvalid
				}
				next.RequirementText = ""
			default:
				return false, ErrDemandInvalid
			}
		} else if r.TextOperation != "" {
			return false, ErrDemandInvalid
		}
		if len(next.RequirementText) > 8192 {
			return false, ErrDemandInvalid
		}
		if r.SourceOperation == "replace" || r.SourceOperation == "remove" {
			if len(r.SourceIDs) == 0 || r.SourceOperation == "remove" && len(r.Sources) > 0 {
				return false, ErrDemandInvalid
			}
			for _, id := range r.SourceIDs {
				if !slices.ContainsFunc(next.Sources, func(s protocol.MaterialSource) bool { return s.ID == id }) {
					return false, ErrDemandConflict
				}
			}
			next.Sources = slices.DeleteFunc(next.Sources, func(s protocol.MaterialSource) bool { return slices.Contains(r.SourceIDs, s.ID) })
		} else if r.SourceOperation != "" && r.SourceOperation != "append" || len(r.SourceIDs) > 0 {
			return false, ErrDemandInvalid
		}
		for _, source := range r.Sources {
			s, err := normalizeMaterialSource(source)
			if err != nil {
				return false, err
			}
			if slices.ContainsFunc(next.Sources, func(old protocol.MaterialSource) bool { return old.Type == s.Type && old.URL == s.URL }) {
				continue
			}
			if slices.ContainsFunc(next.Sources, func(old protocol.MaterialSource) bool { return old.ID == s.ID }) {
				return false, ErrDemandConflict
			}
			next.Sources = append(next.Sources, s)
		}
		if len(next.Sources) > 32 || reflect.DeepEqual(next, m.Input) || len(next.Sources) == 0 && len(m.Input.Sources) == 0 && next.RequirementText == m.Input.RequirementText {
			return false, ErrDemandInvalid
		}
		next.SourceRevision++
		m.Input = next
		m.Basis = nil
		m.Approval = nil
		d.State.SourceRevision = next.SourceRevision
	case "resend_auth":
		if m.Wait == nil || m.Wait.Reason != "feishu-auth" {
			return false, ErrDemandConflict
		}
	case "recheck_auth":
		if m.Wait == nil || (m.Wait.Reason != "feishu-auth" && m.Wait.Reason != "feishu-permission") {
			return false, ErrDemandConflict
		}
	case "recheck_ui":
		if m.Wait == nil || m.Wait.Reason != "ui-save" {
			return false, ErrDemandConflict
		}
	case "recheck_conflict":
		if q.Kind != "materials-conflict" {
			return false, ErrDemandConflict
		}
	default:
		return false, ErrDemandInvalid
	}
	m.Question = nil
	m.Wait = nil
	d.State.Question = ""
	d.State.Answer = ""
	if r.Choice == "recheck_auth" {
		d.State.Answer = "已授权"
	}
	if r.Choice == "resend_auth" {
		d.State.Answer = "重新发起授权"
	}
	if r.Choice == "recheck_ui" {
		d.State.Answer = "已保存"
	}
	d.State.FeishuQuestion = false
	d.Status = "preparing"
	return true, nil
}
