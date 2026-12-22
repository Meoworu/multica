package service

import (
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

const generalVersion = "general-v1"
const generalKey = "gflight-general-development"

type generalHistory struct {
	Phase   string `json:"phase"`
	Summary string `json:"summary"`
}
type generalEvidenceRow struct {
	ID     string `json:"acceptance_id"`
	Task   string `json:"task_id"`
	Result string `json:"result"`
	Detail string `json:"detail"`
}
type generalState struct {
	RequirementText  string                    `json:"requirement_text,omitempty"`
	Cancelling       bool                      `json:"cancelling,omitempty"`
	Docs             protocol.GeneralDocs      `json:"docs"`
	ClaimRevision    int64                     `json:"claim_revision"`
	Summary          string                    `json:"summary,omitempty"`
	Next             string                    `json:"next,omitempty"`
	Risks            string                    `json:"risks,omitempty"`
	Unverified       string                    `json:"unverified,omitempty"`
	Feedback         string                    `json:"feedback,omitempty"`
	Review           string                    `json:"review,omitempty"`
	ReportDigest     string                    `json:"report_digest,omitempty"`
	Verdict          string                    `json:"verdict,omitempty"`
	History          []generalHistory          `json:"history,omitempty"`
	Evidence         []generalEvidenceRow      `json:"evidence,omitempty"`
	Inputs           string                    `json:"inputs,omitempty"`
	DecisionID       string                    `json:"decision_id,omitempty"`
	RevisionKind     string                    `json:"revision_kind,omitempty"`
	MetricsDeadline  *time.Time                `json:"metrics_deadline,omitempty"`
	TimingIncomplete bool                      `json:"timing_incomplete,omitempty"`
	Pending          *protocol.GeneralEvidence `json:"pending,omitempty"`
}

func (g *generalState) ready(now time.Time, complete bool) bool {
	if complete {
		return true
	}
	if g.MetricsDeadline == nil {
		deadline := now.Add(30 * time.Second)
		g.MetricsDeadline = &deadline
	}
	if now.Before(*g.MetricsDeadline) {
		return false
	}
	g.TimingIncomplete = true
	return true
}

func generalBranch(p, b, id string) (string, error) {
	if p != "" && !demandPMO.MatchString(p) {
		return "", ErrDemandInvalid
	}
	if b == "" {
		b = p
	}
	if b == "" {
		b = "general/" + id
	}
	if !validDemandRef(b) || strings.HasPrefix(b, "refs/") || strings.EqualFold(b, "HEAD") || strings.EqualFold(b, "main") || strings.EqualFold(b, "master") {
		return "", ErrDemandInvalid
	}
	return b, nil
}

func (d *demandRecord) blockGeneral(reason string) {
	d.Status = "blocked"
	d.BlockedReason = reason
	d.State.General.Next = d.Phase
}

func (d *demandRecord) generalNext(phase string) {
	g := d.State.General
	if phase == "develop" || phase == "product" || phase == "planning" {
		g.Verdict = ""
		g.ReportDigest = ""
		g.DecisionID = ""
		g.MetricsDeadline = nil
		d.State.Review = nil
	}
	d.Phase = phase
	d.Attempt = 1
	d.Status = "preparing"
	g.Next = phase
}

func generalRole(phase string) string {
	switch phase {
	case "product", "planning":
		return "general-" + phase
	case "develop":
		return "general-developer"
	case "review", "confirm", "recheck":
		return "general-review"
	}
	return ""
}

func (d *demandRecord) awaitSelfTest() {
	d.Phase = "self_test"
	d.Status = "awaiting_user"
	d.State.General.Next = d.Phase
	d.State.General.MetricsDeadline = nil
}

func (d *demandRecord) validRecheck(ev protocol.GeneralEvidence) bool {
	g, r := d.State.General, d.State.Review
	return r != nil && r.Verdict == "PASS" && r.Digest == g.ReportDigest && r.Head == d.BaseSHA && r.Tree == ev.Tree && r.SpecDigest == ev.Inputs && ev.Inputs == g.Inputs && ev.Docs == g.Docs
}

// Only route backwards. Never adopt the unregistered snapshot as a new baseline.
func (d *demandRecord) invalidateGeneral(observed protocol.GeneralDocs) {
	g := d.State.General
	phase := "develop"
	if d.Phase == "product" || d.Phase == "planning" {
		phase = d.Phase
	}
	if observed.Plan != "" {
		if observed.Spec != g.Docs.Spec {
			phase = "product"
		} else if phase != "product" && observed.Plan != g.Docs.Plan {
			phase = "planning"
		}
	}
	d.Round++
	d.generalNext(phase)
}

func (d *demandRecord) releaseGeneral() {
	d.Epoch++
	d.Status = "released"
	d.State.AcceptanceResult = "cancelled"
	d.TaskID = pgtype.UUID{}
	g := d.State.General
	g.Cancelling = false
	g.Pending = nil
	g.DecisionID = ""
	g.Verdict = ""
	g.ReportDigest = ""
	g.Next = ""
	d.State.Review = nil
}
