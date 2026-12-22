package service

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"slices"
	"strings"
)

type manualException struct {
	ID          string   `json:"assertion_id"`
	Result      string   `json:"result"`
	Actual      string   `json:"actual"`
	Attachments []string `json:"attachment_ids,omitempty"`
}
type manualChoice struct {
	PathID     string            `json:"path_id"`
	Choice     string            `json:"choice"`
	Reason     string            `json:"reason,omitempty"`
	Remaining  bool              `json:"remaining_passed,omitempty"`
	Exceptions []manualException `json:"exceptions,omitempty"`
}

func (d *demandRecord) validateImages(ctx context.Context, tx pgx.Tx, paths []manualChoice) error {
	seen := map[string]bool{}
	for _, p := range paths {
		for _, a := range p.Exceptions {
			for _, id := range a.Attachments {
				key, err := util.ParseUUID(id)
				if err != nil || seen[id] || len(seen) >= 32 {
					return ErrDemandInvalid
				}
				seen[id] = true
				var ok bool
				if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM attachment WHERE id=$1 AND workspace_id=$2 AND issue_id=$3 AND uploader_type='member' AND uploader_id=$4 AND content_type LIKE 'image/%')`, key, d.WorkspaceID, d.IssueID, d.ActorID).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return ErrDemandForbidden
				}
			}
		}
	}
	return nil
}

// Build results on copies so no partial path survives a rejected batch.
func (m *manualSession) batch(r DemandRequest) error {
	draft := r.Choice == "save_manual_draft"
	if m.Stage != "path" || m.Round != r.Round || m.Digest == "" || m.Digest != r.Digest || m.DraftRevision != r.DraftRevision || len(m.Pending) == 0 {
		return ErrDemandConflict
	}
	if draft && r.FinalAction != "" || !draft && r.Choice != "submit_manual_batch" || r.Attachment != "" {
		return ErrDemandInvalid
	}
	choices := map[string]manualChoice{}
	for _, v := range r.Paths {
		if _, ok := choices[v.PathID]; ok || !slices.Contains(m.Pending, v.PathID) {
			return ErrDemandInvalid
		}
		choices[v.PathID] = v
	}
	paths := slices.Clone(m.Paths)
	for i, p := range paths {
		if !slices.Contains(m.Pending, p.ID) {
			continue
		}
		v, ok := choices[p.ID]
		if !ok && !draft {
			return ErrDemandInvalid
		}
		if err := applyChoice(&paths[i], v, draft); err != nil {
			return err
		}
		paths[i].SourceRound = m.Round
	}
	if draft {
		m.Draft = r.Paths
		m.DraftRevision++
		return nil
	}
	allowed := manualTotals(paths).Disabled["accept_commit"] == ""
	if allowed && r.FinalAction != "confirm_local" || !allowed && r.FinalAction != "report_only" {
		return ErrDemandConflict
	}
	m.Paths = paths
	m.FinalAction = r.FinalAction
	m.Stage = "report"
	m.Draft = nil
	m.Pending = nil
	return nil
}

func applyChoice(p *protocol.ManualPath, v manualChoice, draft bool) error {
	if len(v.Reason) > 8192 {
		return ErrDemandInvalid
	}
	switch v.Choice {
	case "", "skip", "pass":
		if v.Choice == "" && !draft || len(v.Exceptions) > 0 || v.Remaining || v.Choice != "skip" && v.Reason != "" || v.Choice == "skip" && !draft && strings.TrimSpace(v.Reason) == "" {
			return ErrDemandInvalid
		}
	case "partial", "fail":
		if v.Reason != "" || !draft && len(v.Exceptions) == 0 {
			return ErrDemandInvalid
		}
	default:
		return ErrDemandInvalid
	}
	entries := map[string]manualException{}
	failed := false
	for _, e := range v.Exceptions {
		if _, ok := entries[e.ID]; ok || !slices.Contains([]string{"failed", "skipped", "unverified"}, e.Result) || len(e.Actual) > 8192 || !draft && strings.TrimSpace(e.Actual) == "" {
			return ErrDemandInvalid
		}
		if e.Result == "failed" {
			failed = true
		}
		entries[e.ID] = e
	}
	if !draft && (v.Choice == "fail") != failed {
		return ErrDemandInvalid
	}
	p.Assertions = slices.Clone(p.Assertions)
	passed := map[string]bool{}
	for i := range p.Assertions {
		a := &p.Assertions[i]
		e, exception := entries[a.ID]
		delete(entries, a.ID)
		a.AttachmentIDs = nil
		switch {
		case v.Choice == "skip":
			a.Result, a.Actual = "skipped", v.Reason
		case slices.ContainsFunc(a.Depends, func(dep string) bool { return !passed[dep] }):
			if !draft && exception && e.Result != "unverified" {
				return ErrDemandInvalid
			}
			a.Result, a.Actual = "unverified", "前置条件未满足"
		case exception:
			a.Result, a.Actual, a.AttachmentIDs = e.Result, e.Actual, e.Attachments
		default:
			if !draft && v.Choice != "pass" && !v.Remaining {
				return ErrDemandInvalid
			}
			a.Result, a.Actual = "passed", ""
		}
		passed[a.ID] = a.Result == "passed"
	}
	if len(entries) > 0 {
		return ErrDemandInvalid
	}
	return nil
}
