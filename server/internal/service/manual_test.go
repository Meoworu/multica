package service

import (
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"strings"
	"testing"
)

func TestManualExceptions(t *testing.T) {
	for _, c := range []struct {
		note string
		want [4]int
	}{
		{"全部通过", [4]int{3, 0, 0, 0}}, {"2，目的地显示为空", [4]int{2, 1, 0, 0}}, {"2 目的地为空，3 跳过", [4]int{1, 1, 1, 0}}, {"1 点击搜索无响应，未进入列表", [4]int{0, 1, 0, 2}}, {"跳过本路径", [4]int{0, 0, 3, 0}},
	} {
		p := protocol.ManualPath{Assertions: []protocol.ManualAssertion{{ID: "a"}, {ID: "b", Depends: []string{"a"}}, {ID: "c", Depends: []string{"a"}}}}
		action := "exceptions"
		if c.note == "全部通过" {
			action = "pass_all"
		}
		if c.note == "跳过本路径" {
			action = "skip_path"
		}
		if err := settlePath(&p, action, c.note); err != nil || counts(p) != c.want {
			t.Fatal(c.note, err, p)
		}
	}
}
func TestManualInvalid(t *testing.T) {
	p := protocol.ManualPath{Assertions: []protocol.ManualAssertion{{ID: "a"}}}
	for _, n := range []string{"", "1 不通过", "2 failed", "1 skip，1 other"} {
		if settlePath(&p, "exceptions", n) == nil {
			t.Fatal(n)
		}
	}
}

func TestManualReviewProgress(t *testing.T) {
	var d demandRecord
	d.State.Head = strings.Repeat("a", 40)
	d.State.CandidateTree = strings.Repeat("b", 40)
	for i := 1; i <= 11; i++ {
		id := dbid.NewV7()
		r := &protocol.ReviewReceipt{TaskID: util.UUIDToString(id), Head: d.State.Head, Tree: d.State.CandidateTree, SpecDigest: strings.Repeat("c", 64), Digest: strings.Repeat("d", 64), Verdict: "BLOCKED"}
		if i == 11 {
			r.Verdict = "PASS"
			r.Criteria = map[string]bool{"a": true}
			r.BaselineDigest = strings.Repeat("a", 64)
			r.DesignDigest = "invalid"
			if err := d.finishReview(r, id); err == nil {
				t.Fatal("invalid evidence accepted")
			}
			r.DesignDigest = strings.Repeat("b", 64)
		}
		if d.finishReview(nil, id) == nil || d.finishReview(r, id) != nil || d.finishReview(r, id) == nil {
			t.Fatal(i)
		}
		if len(d.State.ReviewHistory) != i || i <= 10 && (d.State.Blocks != i || d.State.Manual != nil) {
			t.Fatal(i)
		}
	}
	if d.State.Blocks != 0 || d.State.Manual.Stage != "choice" {
		t.Fatal(d.Status)
	}
}

func TestManualRepairScope(t *testing.T) {
	var d demandRecord
	d.RunID = dbid.NewV7()
	d.State.Review = &protocol.ReviewReceipt{Verdict: "PASS", Tree: "tree", SpecDigest: "spec", Impact: []string{"c"}, Basis: "shared dependency"}
	d.State.Review.Criteria = map[string]bool{}
	m := &manualSession{Round: 1, Repairing: true, SpecDigest: "spec"}
	d.State.Manual = m
	plan := &protocol.ManualPlan{RunID: util.UUIDToString(d.RunID), Tree: "tree", SpecDigest: "spec"}
	for _, id := range []string{"a", "b", "c", "d"} {
		path := protocol.ManualPath{ID: id, Name: id, Steps: []string{id}}
		for _, n := range []string{"1", "2", "3"} {
			d.State.Review.Criteria[id+n] = true
			path.Assertions = append(path.Assertions, protocol.ManualAssertion{ID: id + n, Expected: n, Sources: []string{id + n}})
		}
		plan.Paths = append(plan.Paths, path)
		path.Assertions = append([]protocol.ManualAssertion(nil), path.Assertions...)
		if err := settlePath(&path, "pass_all", ""); err != nil {
			t.Fatal(err)
		}
		m.Paths = append(m.Paths, path)
	}
	m.Paths[0].Assertions[0].Result = "failed"
	if err := d.checklist(plan); err != nil || strings.Join(m.Pending, ",") != "a,c" || m.Round != 2 {
		t.Fatal(err, m)
	}
	if counts(m.Paths[1])[0] != 3 || counts(m.Paths[3])[0] != 3 {
		t.Fatal(m.Paths)
	}
}

func TestManualPlanConfirmation(t *testing.T) {
	var d demandRecord
	d.Status = "awaiting_user"
	d.Phase = "planning"
	d.ActorID = dbid.NewV7()
	d.State.Question = "Confirm plan?"
	d.State.QuestionID = "plan"
	r := DemandRequest{Choice: "answer", QuestionID: "plan", Note: "use option A"}
	if _, err := d.decide(dbid.NewV7(), r); err == nil {
		t.Fatal("unrelated actor")
	}
	if enqueue, err := d.decide(d.ActorID, r); err != nil || !enqueue || d.State.Answer != r.Note || d.State.Question != "" || d.Phase != "planning" || d.Status != "preparing" {
		t.Fatal(d, err)
	}
	if _, err := d.decide(d.ActorID, r); err == nil {
		t.Fatal("duplicate response")
	}
}

func TestManualBaselineRevision(t *testing.T) {
	var d demandRecord
	d.RunID = dbid.NewV7()
	m := &manualSession{Round: 1, SpecDigest: "old", Repairing: true, Paths: []protocol.ManualPath{{ID: "retired"}}}
	d.State.Manual = m
	r := &protocol.ReviewReceipt{Verdict: "PASS", Tree: "tree", SpecDigest: "old", Criteria: map[string]bool{"AC-1": true}}
	d.State.Review = r
	plan := &protocol.ManualPlan{RunID: util.UUIDToString(d.RunID), Tree: r.Tree, SpecDigest: r.SpecDigest, Paths: []protocol.ManualPath{{ID: "new", Name: "new", Steps: []string{"open"}, Assertions: []protocol.ManualAssertion{{ID: "a", Expected: "visible", Sources: []string{"AC-1"}}}}}}
	if d.checklist(plan) == nil {
		t.Fatal("removed path without a spec change")
	}
	r.SpecDigest = "new"
	plan.SpecDigest = "new"
	r.Criteria["AC-2"] = true
	if d.checklist(plan) == nil {
		t.Fatal("missing source accepted")
	}
	delete(r.Criteria, "AC-2")
	optional := false
	plan.Paths[0].Assertions[0].Required = &optional
	if d.checklist(plan) == nil {
		t.Fatal("required source downgraded")
	}
	plan.Paths[0].Assertions[0].Required = nil
	if err := d.checklist(plan); err != nil || m.Round != 2 || len(m.Pending) != 1 || m.Pending[0] != "new" {
		t.Fatal(err, m)
	}
}

func TestDirectMaterialsAnswer(t *testing.T) {
	d := demandRecord{Status: "awaiting_user", Phase: "materials", ActorID: dbid.NewV7(), RunID: dbid.NewV7(), PMO: "FD-123", Branch: "FD-123"}
	d.State = demandState{Question: "Provide UI?", QuestionID: "q1", RoleKey: "materials", Agent: dbid.NewV7(), MaterialAttempt: strings.Repeat("a", 64)}
	r := DemandRequest{Choice: "answer", QuestionID: "q1", Note: "No UI"}
	for _, invalid := range []DemandRequest{{Choice: "answer", QuestionID: "old", Note: r.Note}, {Choice: "answer", Note: r.Note}, {Choice: "answer", QuestionID: "q1", Note: " "}, {Choice: "answer", QuestionID: "q1", Note: "https://example.org/?token=secret"}} {
		if _, err := d.decide(d.ActorID, invalid); err == nil {
			t.Fatal("invalid reply accepted")
		}
	}
	if _, err := d.decide(dbid.NewV7(), r); err == nil {
		t.Fatal("wrong actor")
	}
	if enqueue, err := d.decide(d.ActorID, r); err != nil || !enqueue || d.State.Answer != r.Note || d.Status != "preparing" || d.Phase != "materials" {
		t.Fatal(d, err)
	}
	if _, err := d.decide(d.ActorID, r); err == nil {
		t.Fatal("duplicate reply")
	}
	d.Status = "blocked"
	replacement := DemandRequest{QuestionID: d.State.QuestionID, Choice: "replace_tech_doc", Development: &protocol.Development{PMO: d.PMO, TechDocURL: "https://example.feishu.cn/docx/test"}}
	if enqueue, err := d.decide(d.ActorID, replacement); err != nil || !enqueue || d.State.TechDocURL != replacement.Development.TechDocURL || d.State.SourceRevision != 1 || d.State.Answer != "" {
		t.Fatal(d, err)
	}
	d.Status = "ready"
	if enqueue, err := d.decide(d.ActorID, DemandRequest{Choice: "withdraw_tech_doc"}); err != nil || !enqueue || d.State.TechDocURL != "" || d.State.SourceRevision != 2 {
		t.Fatal(d, err)
	}
}

func TestInteractionBatch(t *testing.T) {
	m := manualSession{Stage: "path", Round: 1, Digest: "list"}
	req := DemandRequest{Choice: "submit_manual_batch", FinalAction: "report_only", Round: 1, Digest: "list"}
	for i, n := range []int{4, 3, 3, 3, 4, 2} {
		id := string(rune('A' + i))
		p := protocol.ManualPath{ID: id}
		for j := 0; j < n; j++ {
			p.Assertions = append(p.Assertions, protocol.ManualAssertion{ID: id + string(rune('1'+j))})
		}
		m.Paths = append(m.Paths, p)
		m.Pending = append(m.Pending, id)
		v := manualChoice{PathID: id, Choice: "pass"}
		if i == 1 || i == 2 {
			v.Remaining = true
			v.Choice = "fail"
			result := "failed"
			if i == 2 {
				result = "unverified"
				v.Choice = "partial"
			}
			v.Exceptions = []manualException{{ID: id + "1", Result: result, Actual: "offline"}}
		}
		if i == 5 {
			v.Choice = "skip"
			v.Reason = "offline"
		}
		req.Paths = append(req.Paths, v)
	}
	for _, wrong := range []string{"", "confirm_local"} {
		bad := req
		bad.FinalAction = wrong
		if m.batch(bad) == nil || m.Stage != "path" {
			t.Fatal("intent")
		}
	}
	draft := req
	draft.Choice = "save_manual_draft"
	if m.batch(draft) == nil {
		t.Fatal("draft with action")
	}
	draft.FinalAction = ""
	if m.batch(draft) != nil || m.Stage != "path" || len(m.Pending) != 6 || m.ReportDigest != "" || m.batch(draft) == nil {
		t.Fatal("draft")
	}
	req.DraftRevision = 1
	if err := m.batch(req); err != nil {
		t.Fatal(err)
	}
	if got := manualTotals(m.Paths).Totals; got != [4]int{15, 1, 2, 1} {
		t.Fatal(got)
	}
	if m.batch(req) == nil {
		t.Fatal("repeated")
	}
}

func TestManualSeparateApproval(t *testing.T) {

	d := demandRecord{RunID: dbid.NewV7(), ActorID: dbid.NewV7(), Status: "verifying", Phase: "manual-test"}
	s := &d.State
	s.Interaction = true

	s.Head = strings.Repeat("a", 40)
	s.CandidateTree = strings.Repeat("b", 40)
	s.Review = &protocol.ReviewReceipt{Head: s.Head, Tree: s.CandidateTree, Verdict: "PASS", SpecDigest: "spec"}
	required := true
	m := &manualSession{Stage: "path", SpecDigest: "spec", Round: 1, Digest: "list", Pending: []string{"p"}, Paths: []protocol.ManualPath{{ID: "p", Assertions: []protocol.ManualAssertion{{ID: "a", Required: &required}}}}}
	s.Manual = m
	r := DemandRequest{RunID: d.RunID.String(), Head: s.Head, CandidateTree: s.CandidateTree, Choice: "submit_manual_batch", Round: 1, Digest: "list", Paths: []manualChoice{{PathID: "p", Choice: "pass"}}, FinalAction: "confirm_local"}

	if _, e := d.decide(d.ActorID, r); e == nil {
		t.Fatal("batch authorized")
	}
	r.FinalAction = "report_only"
	if run, e := d.decide(d.ActorID, r); e != nil || run || s.Approval != nil || m.Stage != "report" {
		t.Fatal(e, m)
	}
	m.ReportDigest = "sealed"
	r.Paths = nil
	r.FinalAction = ""
	r.ReportDigest = "old"
	r.Choice = "accept_commit"
	if _, e := d.decide(d.ActorID, r); e == nil {
		t.Fatal("stale report")
	}
	r.ReportDigest = m.ReportDigest
	r.Choice = "record_only"
	if run, e := d.decide(d.ActorID, r); e != nil || run || s.Approval != nil || !m.Recorded {
		t.Fatal(e)
	}
	r.Choice = "resume_report"
	if run, e := d.decide(d.ActorID, r); e != nil || run || m.Recorded {
		t.Fatal(e)
	}
	r.Choice = "accept_commit"
	if run, e := d.decide(d.ActorID, r); e != nil || !run || s.Approval == nil {
		t.Fatal(e)
	}
	if _, e := d.decide(d.ActorID, r); e == nil {
		t.Fatal("replay")
	}
}
