package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func sampleAnalysis() *protocol.Analysis {
	a := &protocol.Analysis{GatePassed: true, ArtifactDigest: strings.Repeat("a", 64)}
	for _, level := range []string{"HIGH", "LOW"} {
		a.Findings = append(a.Findings, protocol.Finding{ID: level, Level: level, Location: "spec.md", Impact: "risk", Suggestion: "fix"})
	}
	a.FindingsDigest = protocol.FindingsDigest(a.Findings)
	return a
}

func TestConfirmationGate(t *testing.T) {
	d := demandRecord{Phase: "planning"}
	a := sampleAnalysis()
	r := protocol.Confirmation{Version: 1, Kind: "complete", Next: "developer", Analysis: a}
	ev := protocol.DirectEvidence{Confirmation: &r}
	if d.acceptConfirmation(ev) {
		t.Fatal("unapproved handoff")
	}
	d.State.Confirmation = &protocol.Confirmation{Kind: "ask", Analysis: a}
	d.State.Decisions = map[string]string{"HIGH": "ignore", "LOW": "fix"}
	if d.acceptConfirmation(ev) {
		t.Fatal("fix not applied")
	}
	d.State.Decisions["LOW"] = "ignore"
	if !d.acceptConfirmation(ev) {
		t.Fatal("explicit decisions rejected")
	}
}

func TestConfirmationConcurrentDecision(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := t.Context()
	a := sampleAnalysis()
	ws, id, q := dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
	s := demandState{ConfirmVersion: 1, RoleKey: "planning", Question: "Decide", QuestionID: util.UUIDToString(q), Confirmation: &protocol.Confirmation{Version: 1, Kind: "ask", Analysis: a}}
	_, e := pool.Exec(ctx, `INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,run_id,phase,status,state)
 VALUES($1,$2,$1,$1,$1,$1,'fixture',$1,'direct','FD-1','test','squad',$1,'planning','awaiting_user',$3)`, id, ws, s)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		for _, table := range []string{"confirmation_decision", "confirmation_event", "demand_workspace"} {
			if _, e := pool.Exec(context.Background(), "DELETE FROM "+table+" WHERE workspace_id=$1", ws); e != nil {
				t.Error(e)
			}
		}
	}()
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	svc := TaskService{TxStarter: pool}
	other := dbid.NewV7()
	own, err := svc.GetDemand(ctx, ws, id, id)
	if err != nil || !strings.Contains(string(own), `"can_answer":true`) || !strings.Contains(string(own), "Decide") {
		t.Fatalf("initiator view: %v", err)
	}
	restricted, err := svc.GetDemand(ctx, ws, id, other)
	if err != nil || !strings.Contains(string(restricted), `"can_answer":false`) || strings.Contains(string(restricted), "Decide") || strings.Contains(string(restricted), "spec.md") {
		t.Fatalf("restricted view: %v", err)
	}
	event := util.UUIDToString(dbid.NewV7())
	for i := 0; i < 2; i++ {
		if _, err = svc.ConfirmationHistory(ctx, ws, id, id, false, 0, "no_device", event); err != nil {
			t.Fatal(err)
		}
	}
	page, err := svc.ConfirmationHistory(ctx, ws, id, other, true, 0, "", "")
	if err != nil || len(page) != 1 || strings.Contains(string(page[0].Detail), "Decide") {
		t.Fatalf("admin access: %v", err)
	}
	if _, err = svc.ConfirmationHistory(ctx, ws, id, other, false, page[0].Seq, "", ""); !errors.Is(err, ErrDemandForbidden) {
		t.Fatal("access persisted after revocation")
	}
	if page, err = svc.ConfirmationHistory(ctx, ws, id, id, false, 0, "", ""); err != nil || len(page) != 1 {
		t.Fatalf("initiator history: %v", err)
	}
	req := DemandRequest{RunID: util.UUIDToString(id), QuestionID: s.QuestionID, ArtifactDigest: a.ArtifactDigest, FindingsDigest: a.FindingsDigest, Choice: "resolve_analysis"}
	run := func(action string, rollback bool) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			d, e := demandRead(ctx, tx, ws, id, false, true)
			if e != nil {
				return e
			}
			r := req
			r.Decisions = []FindingDecision{{"HIGH", action}}
			if _, e = d.confirmationAction(ctx, tx, "decision", r); e != nil {
				return e
			}
			if e = d.save(ctx, tx); e != nil {
				return e
			}
			if rollback {
				return pgx.ErrTxClosed
			}
			return nil
		})
	}
	if !errors.Is(run("fix", true), pgx.ErrTxClosed) {
		t.Fatal("rollback failed")
	}
	start := make(chan struct{})
	out := make(chan error, 2)
	for _, action := range []string{"fix", "ignore"} {
		go func() { <-start; out <- run(action, false) }()
	}
	close(start)
	x, y := <-out, <-out
	if (x == nil) == (y == nil) || !errors.Is(errors.Join(x, y), ErrDemandInvalid) {
		t.Fatalf("double decision: %v %v", x, y)
	}
	tx, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	d, e := demandRead(ctx, tx, ws, id, false, true)
	if e != nil {
		t.Fatal(e)
	}
	if d.Status != "awaiting_user" || len(d.State.Decisions) != 1 || d.Revision != 2 {
		t.Fatal("partial answer advanced")
	}
	req.Bulk = "ignore"
	if enqueue, e := d.confirmationAction(ctx, tx, "decision", req); e != nil || !enqueue || d.Status != "preparing" {
		t.Fatalf("final decision: %v", e)
	}
	if _, e = d.confirmationAction(ctx, tx, "cancel", req); !errors.Is(e, ErrDemandConflict) {
		t.Fatal("late cancel accepted")
	}
}

func TestConfirmationQuestionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		text  string
		valid bool
	}{
		{strings.Repeat("x", 8192), true}, {strings.Repeat("x", 8193), false}, {"  ", false}, {"password=synthetic", false}, {"%74oken%3Dsynthetic", false},
	} {
		d := demandRecord{Phase: "product"}
		ev := protocol.DirectEvidence{Question: tc.text, Confirmation: &protocol.Confirmation{Version: 1, Kind: "ask"}}
		if d.acceptConfirmation(ev) != tc.valid {
			t.Errorf("unexpected validation result for %d bytes", len(tc.text))
		}
	}
}

func TestFailedGateRetainsQuestion(t *testing.T) {
	a := sampleAnalysis()
	a.GatePassed = false
	d := demandRecord{Phase: "planning", Status: "awaiting_user", State: demandState{Question: "choose", Confirmation: &protocol.Confirmation{Analysis: a}}}
	req := DemandRequest{Bulk: "ignore", ArtifactDigest: a.ArtifactDigest, FindingsDigest: a.FindingsDigest}
	for _, partial := range []bool{false, true} {
		if partial {
			d.State.Decisions = map[string]string{"LOW": "ignore"}
		}
		for _, bulk := range []bool{false, true} {
			r := req
			if !bulk {
				r.Bulk = ""
				r.Decisions = []FindingDecision{{"HIGH", "ignore"}}
				if !partial {
					r.Decisions = append(r.Decisions, FindingDecision{"LOW", "ignore"})
				}
			}
			if enqueue, err := d.resolveAnalysis(t.Context(), nil, r); err != ErrDemandInvalid || enqueue || d.Status != "awaiting_user" || d.State.Question == "" || d.State.Decisions["HIGH"] != "" || (partial && d.State.Decisions["LOW"] != "ignore") {
				t.Fatal("invalid resolution changed state")
			}
		}
	}
}

func TestQuestionDigestChangesWithOption(t *testing.T) {
	a := protocol.Confirmation{}
	if json.Unmarshal([]byte(`{"questions":[{"id":"a","title":"Choose","options":[{"id":"x","label":"One"},{"id":"y","label":"Two"}]}]}`), &a) != nil {
		t.Fatal("decode")
	}
	first := a.QuestionsDigest("prompt")
	a.Questions[0].Options[1].Label = "Three"
	if first == "" || first == a.QuestionsDigest("prompt") {
		t.Fatal("stale answer could cross versions")
	}
}

func TestQuestionAnswerVersionAndCancel(t *testing.T) {
	q := protocol.Confirmation{}
	if err := json.Unmarshal([]byte(`{"version":1,"kind":"ask","questions":[{"id":"a","title":"Choose","options":[{"id":"x","label":"One"},{"id":"y","label":"Two"}]}]}`), &q); err != nil {
		t.Fatal(err)
	}
	run := dbid.NewV7()
	d := demandRecord{Phase: "product", Status: "awaiting_user", RunID: run, ActorID: dbid.NewV7(), State: demandState{Interaction: true, Question: "Pick", QuestionID: "q"}}
	if !d.acceptConfirmation(protocol.DirectEvidence{Confirmation: &q, Question: "Pick"}) {
		t.Fatal("valid question rejected")
	}
	var r DemandRequest
	if err := json.Unmarshal([]byte(`{"choice":"answer","question_id":"q","answers":[{"question_id":"a","option_ids":["x"]}]}`), &r); err != nil {
		t.Fatal(err)
	}
	r.RunID = util.UUIDToString(run)
	r.QuestionDigest = q.QuestionsDigest("Reworded")
	if _, err := d.confirmationAction(t.Context(), nil, "decision", r); !errors.Is(err, ErrDemandConflict) {
		t.Fatal("stale digest accepted")
	}
	r.QuestionDigest = q.QuestionDigest
	cancelled := d
	if _, err := cancelled.confirmationAction(t.Context(), nil, "cancel", r); err != nil {
		t.Fatal(err)
	}
	if _, err := cancelled.confirmationAction(t.Context(), nil, "decision", r); !errors.Is(err, ErrDemandConflict) {
		t.Fatal("answered cancelled question")
	}
	if ok, err := d.confirmationAction(t.Context(), nil, "decision", r); err != nil || !ok || !strings.Contains(d.State.Answer, "One") || !strings.Contains(d.State.Answer, "x") {
		t.Fatal("missing label or option", err)
	}
	if _, err := d.confirmationAction(t.Context(), nil, "cancel", r); !errors.Is(err, ErrDemandConflict) {
		t.Fatal("cancelled answered question")
	}
}
