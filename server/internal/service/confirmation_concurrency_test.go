package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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

func TestQuestionConcurrentExecutionRetry(t *testing.T) {
	pool := sharedTestPool(t)
	for _, phase := range []string{"planning", "developer", "senior"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			ws, id, q := dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
			defer func() {
				for _, table := range []string{"issue_question_execution", "issue_question_reply", "issue_question", "demand_workspace"} {
					if _, err := pool.Exec(context.Background(), "DELETE FROM "+table+" WHERE workspace_id=$1", ws); err != nil {
						t.Error(err)
					}
				}
			}()
			// Leave the agent unavailable so the committed retry remains observable.
			insert := func(stmt string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, stmt, args...); err != nil {
					t.Fatal(err)
				}
			}
			insert(`INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,run_id,phase,status,blocked_reason,state)
 VALUES($1,$2,$1,$1,$1,$1,'fixture',$1,'direct','FD-1','test','squad',$1,$4,'blocked','member_failed',jsonb_build_object('agent',$3::uuid,'interaction',true))`, id, ws, q, phase)
			insert(`INSERT INTO issue_question(id,workspace_id,issue_id,source,ask_key,digest,actor_id,author_agent,demand_id,run_id,phase,round,question_id,kind,subject_id,subject_revision,step,snapshot,allowed_actions,status,delivery)
 VALUES($3,$2,$1,'direct','ask','digest',$1,$3,$1,$1,$4,1,'q','demand',$1,1,$4,'{}','{}','answered','sent')`, id, ws, q, phase)
			insert(`INSERT INTO issue_question_reply(workspace_id,issue_id,question_id,reply_id,actor_id,digest,snapshot) VALUES($2,$1,$3,'answer',$1,'digest','{}')`, id, ws, q)
			insert(`INSERT INTO issue_question_execution(workspace_id,issue_id,reply_id,step,target_agent,expected_revision,task_id,status) VALUES($2,$1,'answer',$4,$3,1,$3,'failed')`, id, ws, q, phase)
			svc := TaskService{TxStarter: pool}
			issue := db.Issue{ID: id, WorkspaceID: ws, ProjectID: id}
			start := make(chan struct{})
			results := make(chan error, 2)
			for _, key := range []string{"window1", "window2"} {
				go func() {
					<-start
					results <- svc.RetryExecution(ctx, issue, q, id, protocol.QuestionRetry{Step: "execution", Attempt: 1, RequestID: key})
				}()
			}
			close(start)
			a, b := <-results, <-results
			if a != nil {
				a, b = b, a
			}
			if a != nil || !errors.Is(b, ErrDemandConflict) {
				t.Fatalf("retry results: %v, %v", a, b)
			}
			var ok bool
			if err := pool.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(e.attempt=2 AND e.status='waiting' AND e.predecessor=$2 AND e.task_id IS NULL)
 FROM issue_question_execution e JOIN issue_question_reply r USING(workspace_id,issue_id,reply_id) WHERE e.workspace_id=$1`, ws, q).Scan(&ok); err != nil || !ok {
				t.Fatalf("retry lost or duplicated: %v", err)
			}
			var recoverWrites bool
			if err := pool.QueryRow(ctx, `SELECT coalesce((state->>'recover_writes')::boolean,false) FROM demand_workspace WHERE id=$1`, id).Scan(&recoverWrites); err != nil || recoverWrites != (phase != "planning") {
				t.Fatalf("unexpected recovery for %s: %t, %v", phase, recoverWrites, err)
			}
		})
	}
}

func TestQuestionMissingReceiptOnlyBlocksCurrentExecution(t *testing.T) {
	pool := sharedTestPool(t)
	for _, tc := range []struct {
		name, status string
		epoch        any
		want         string
	}{
		{"before claim", "queued", nil, "unverified"},
		{"after claim", "running", 3, "unverified"},
		{"older lease", "running", 2, "running"},
		{"completed", "completed", 3, "completed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			d := demandRecord{WorkspaceID: dbid.NewV7(), IssueID: dbid.NewV7(), TaskID: dbid.NewV7(), Epoch: 3, Revision: 8}
			_, err = tx.Exec(ctx, `INSERT INTO issue_question_execution
 (workspace_id,issue_id,reply_id,step,target_agent,expected_revision,task_id,status,epoch)
 VALUES ($1,$2,'current','planning',$2,7,$3,$4,$5),
 ($1,$2,'other','planning',$2,7,$6,'queued',NULL)`, d.WorkspaceID, d.IssueID, d.TaskID, tc.status, tc.epoch, dbid.NewV7())
			if err != nil {
				t.Fatal(err)
			}
			if err = d.blockMissingReceipt(ctx, tx); err != nil || d.Status != "blocked" || d.BlockedReason != "missing_receipt" {
				t.Fatalf("block: %v", err)
			}
			var ok bool
			err = tx.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(CASE
 WHEN reply_id='other' THEN status='queued' AND expected_revision=7
 WHEN $3::text='unverified' THEN status=$3 AND reason='missing_receipt' AND due_at IS NULL AND expected_revision=9
 ELSE status=$3 AND expected_revision=7 END)
 FROM issue_question_execution WHERE workspace_id=$1 AND issue_id=$2`, d.WorkspaceID, d.IssueID, tc.want).Scan(&ok)
			if err != nil || !ok {
				t.Fatalf("incorrect execution state: %v", err)
			}
		})
	}
}
