package service

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func materialDecisionFixture() (*demandRecord, DemandRequest) {
	actor, issue, run := dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
	b := &protocol.RequirementBasis{Version: 2, TaskID: util.UUIDToString(issue), RunID: util.UUIDToString(run), PMO: "FD-7", SourceRevision: 1, BasisDigest: strings.Repeat("a", 64), HasBasis: true, RequirementText: "Add a filter"}
	q := &protocol.MaterialQuestion{Kind: "materials-review", QuestionID: "question", TaskID: b.TaskID, RunID: b.RunID, SourceRevision: 1, BasisDigest: b.BasisDigest, AvailableActions: []string{"confirm_materials", "supplement_materials"}}
	d := &demandRecord{ActorID: actor, IssueID: issue, RunID: run, PMO: b.PMO, Phase: "materials", Status: "awaiting_user", State: demandState{RoleKey: "materials", QuestionID: q.QuestionID, Materials: &protocol.MaterialState{Version: 2, Input: protocol.MaterialInput{TaskID: b.TaskID, RunID: b.RunID, PMO: b.PMO, SquadKind: "frontend", SourceRevision: 1, RequirementText: b.RequirementText}, Basis: b, Question: q}}}
	r := DemandRequest{Choice: "confirm_materials", QuestionID: q.QuestionID, ReplyID: "reply", ExpectedSourceRevision: 1, BasisDigest: b.BasisDigest}
	return d, r
}

func TestMaterialDecision(t *testing.T) {
	for _, invalid := range []string{"actor", "question", "revision", "digest", "empty", "handed-off", "auth"} {
		t.Run(invalid, func(t *testing.T) {
			d, r := materialDecisionFixture()
			actor := d.ActorID
			switch invalid {
			case "actor":
				actor = dbid.NewV7()
			case "question":
				r.QuestionID = "old"
			case "revision":
				r.ExpectedSourceRevision = 0
			case "digest":
				r.BasisDigest = "old"
			case "empty":
				d.State.Materials.Basis.HasBasis = false
			case "handed-off":
				d.State.Materials.HandedOff = true
			case "auth":
				d.State.Materials.Question.Kind = "feishu-auth"
			}
			if _, err := d.decideMaterials(actor, r); err == nil {
				t.Fatal("accepted invalid approval")
			}
			if d.State.Materials.Approval != nil {
				t.Fatal("failure wrote approval")
			}
		})
	}
	d, r := materialDecisionFixture()
	if ok, err := d.decideMaterials(d.ActorID, r); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if d.State.Materials.Approval == nil || d.State.Materials.HandedOff {
		t.Fatal("approval must await daemon verification")
	}
	if _, err := d.decideMaterials(d.ActorID, r); err == nil {
		t.Fatal("repeated decision queued twice")
	}
}

func TestMaterialSupplement(t *testing.T) {
	d, r := materialDecisionFixture()
	r.Choice = "supplement_materials"
	text := "Support return flights"
	r.RequirementText = &text
	r.Sources = []protocol.MaterialSource{{ID: "tech", Type: "tech-doc", URL: "https://example.feishu.cn/docx/fixture"}}
	if _, err := d.decideMaterials(d.ActorID, r); err != nil {
		t.Fatal(err)
	}
	m := d.State.Materials
	if m.Input.SourceRevision != 2 || m.Input.RequirementText != "Add a filter\n\nSupport return flights" || len(m.Input.Sources) != 1 || m.Basis != nil || m.Approval != nil {
		t.Fatal(m)
	}
	d, r = materialDecisionFixture()
	r.Choice = "supplement_materials"
	if _, err := d.decideMaterials(d.ActorID, r); err == nil {
		t.Fatal("empty operation changed revision")
	}
	if d.State.Materials.Input.SourceRevision != 1 {
		t.Fatal("empty operation changed revision")
	}
	r.Sources = []protocol.MaterialSource{{ID: "bad", Type: "prd", URL: "https://example.test/private"}}
	if _, err := d.decideMaterials(d.ActorID, r); err == nil {
		t.Fatal("expanded document host access")
	}
}

func TestMaterialSourceChanges(t *testing.T) {
	for _, operation := range []string{"append", "replace", "remove", "duplicate", "unknown-target"} {
		t.Run(operation, func(t *testing.T) {
			d, r := materialDecisionFixture()
			m := d.State.Materials
			original := protocol.MaterialSource{ID: "original", Type: "prd", URL: "https://example.feishu.cn/docx/original"}
			m.Input.Sources = []protocol.MaterialSource{original}
			m.Approval = &protocol.MaterialApproval{DecisionID: "old"}
			r.Choice = "supplement_materials"
			r.SourceOperation = operation
			r.Sources = []protocol.MaterialSource{{ID: "new", Type: "ui", URL: "https://zhuque.corp.qunar.com/jarvis/control/figma/check?figmaKey=fixture&pmo=FD-9"}}
			switch operation {
			case "replace":
				r.SourceIDs = []string{"original"}
			case "remove":
				r.SourceIDs = []string{"original"}
				r.Sources = nil
			case "duplicate":
				r.SourceOperation = "append"
				r.Sources = []protocol.MaterialSource{{ID: "another", Type: original.Type, URL: original.URL}}
			case "unknown-target":
				r.SourceOperation = "remove"
				r.SourceIDs = []string{"missing"}
				r.Sources = nil
			}
			_, err := d.decideMaterials(d.ActorID, r)
			if operation == "duplicate" || operation == "unknown-target" {
				if err == nil || m.Input.SourceRevision != 1 || m.Approval == nil {
					t.Fatal("invalid or unchanged source mutated input", err, m)
				}
				return
			}
			if err != nil || m.Input.PMO != "FD-7" || m.Input.RequirementText != "Add a filter" || m.Input.SourceRevision != 2 || m.Approval != nil {
				t.Fatal(err, m)
			}
			want := map[string]int{"append": 2, "replace": 1, "remove": 0}[operation]
			if len(m.Input.Sources) != want {
				t.Fatal(m.Input.Sources)
			}
			if want > 0 && m.Input.Sources[want-1].SourcePMO != "FD-9" {
				t.Fatal("source PMO was not retained")
			}
		})
	}
}

func TestMaterialRecheckDoesNotApprove(t *testing.T) {
	for _, reason := range []string{"feishu-auth", "feishu-permission", "ui-save", "materials-conflict"} {
		t.Run(reason, func(t *testing.T) {
			d, r := materialDecisionFixture()
			m := d.State.Materials
			r.Choice = "recheck_auth"
			if reason == "ui-save" {
				r.Choice = "recheck_ui"
			}
			if reason == "materials-conflict" {
				r.Choice = "recheck_conflict"
				m.Question.Kind = reason
				m.Basis = nil
			}
			m.Question.AvailableActions = []string{r.Choice}
			m.Wait = &protocol.MaterialWait{Reason: reason}
			r.BasisDigest = ""
			if _, err := d.decideMaterials(d.ActorID, r); err != nil {
				t.Fatal(err)
			}
			if m.Approval != nil || m.HandedOff || m.Input.SourceRevision != 1 {
				t.Fatal("recheck approved or changed input")
			}
		})
	}
}

func TestMaterialResendAuthorizationRequiresCurrentAuthQuestion(t *testing.T) {
	for _, reason := range []string{"feishu-auth", "feishu-permission", "ui-save"} {
		t.Run(reason, func(t *testing.T) {
			d, r := materialDecisionFixture()
			r.Choice = "resend_auth"
			d.State.Materials.Question.AvailableActions = []string{r.Choice}
			d.State.Materials.Wait = &protocol.MaterialWait{Reason: reason}
			_, err := d.decideMaterials(d.ActorID, r)
			if reason != "feishu-auth" {
				if err == nil {
					t.Fatal("accepted unrelated question")
				}
				return
			}
			if err != nil || d.State.Answer != "重新发起授权" || d.State.Materials.Approval != nil {
				t.Fatal(err, d.State)
			}
		})
	}
}

func TestMaterialInteractionDisposition(t *testing.T) {
	for _, v := range []string{"none", "unknown", "", "saved"} {
		d, r := materialDecisionFixture()
		d.State.Interaction = true
		r.UIDisposition = v
		ok, err := d.decideMaterials(d.ActorID, r)
		if (ok && err == nil) != (v == "none" || v == "unknown") {
			t.Fatal(v, err)
		}
		if ok {
			if d.State.Materials.Approval.UIDisposition != v {
				t.Fatal(v)
			}
			if _, err = d.decideMaterials(d.ActorID, r); err == nil {
				t.Fatal("replayed")
			}
		}
	}
}

func TestRetryUiInvalidatesMaterialCard(t *testing.T) {
	d, r := materialDecisionFixture()
	d.State.Interaction = true
	m := d.State.Materials
	m.Input.Interaction = true
	m.Question.AvailableActions = append(m.Question.AvailableActions, "retry_ui")
	m.Basis.Missing = []protocol.MaterialItem{{Type: "ui", AcquisitionState: "lookup-error"}}
	old := r
	old.UIDisposition = "unknown"
	r.Choice = "retry_ui"
	r.BasisDigest = ""
	if _, err := d.decideMaterials(d.ActorID, r); err != nil || !m.Input.RetryUI || m.Input.SourceRevision != 2 || m.Basis != nil || m.Approval != nil {
		t.Fatal(err, m)
	}
	if _, err := d.decideMaterials(d.ActorID, old); err == nil {
		t.Fatal("stale approval accepted")
	}
}

func TestMaterialPartialUIRequiresNormalConfirmation(t *testing.T) {
	d, r := materialDecisionFixture()
	d.State.Interaction = true
	m := d.State.Materials
	m.Input.Interaction = true
	m.Basis.Materials = []protocol.MaterialItem{{Type: "ui", Status: "ready"}}
	m.Basis.Missing = []protocol.MaterialItem{{Type: "ui", AcquisitionState: "pending-save"}}
	m.Wait = &protocol.MaterialWait{Reason: "ui-save"}
	r.UIDisposition = "none"
	if _, err := d.decideMaterials(d.ActorID, r); err == nil {
		t.Fatal("discarded acquired UI")
	}
	r.UIDisposition = ""
	if ok, err := d.decideMaterials(d.ActorID, r); err != nil || !ok || m.Approval == nil {
		t.Fatal(ok, err)
	}
}
