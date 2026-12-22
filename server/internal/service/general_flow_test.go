package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGeneralFlow(t *testing.T) {
	for _, c := range []struct{ title, pmo, branch, want string }{
		{"预览待修改文件且不落盘", "", "", ""},
		{"按时间范围查询订单", "", "", ""},
		{"导出列表保留界面筛选条件", "", "", ""},
		{"清理过期记录", "FD-42", "", "FD-42"},
		{"描述含 FD-42", "", "dev/example", "dev/example"},
		{"外部完成", "", "", ""}, {"取消澄清", "", "", ""}, {"取消执行", "", "", ""}, {"取消自测", "", "", ""}, {"等待期间变化", "", "", ""}, {"计时缺失", "", "", ""}, {"关闭采集", "", "", ""},
		{"显式分支", "FD-42", "dev/manual", "dev/manual"},
		{"历史无PMO恢复", "FD-404", "", "FD-404"},
	} {
		t.Run(c.title, func(t *testing.T) { testGeneralFlow(t, c.title, c.pmo, c.branch, c.want) })
	}
}

func testGeneralFlow(t *testing.T, title, pmo, branch, want string) {
	if pmo == "" {
		pmo = "FD-404"
		if branch == "" {
			want = pmo
		}
	}
	names := []string{"general-coordinator", "general-product", "general-planning", "general-developer", "general-review"}
	ctx := t.Context()
	tx, err := sharedTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := db.New(tx)
	svc := NewTaskService(q, tx, nil, events.New())
	ws, actor, issueID, project, sub, cycle, squad, runtime := dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
	t.Setenv("MULTICA_LOCAL_MODE", "1")

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	disabled := title == "关闭采集"
	drift := title == "等待期间变化"
	missing := title == "计时缺失" || drift
	if disabled {
		exec("SET LOCAL multica.metrics=off")
	} else {
		exec("SET LOCAL multica.metrics=on")
	}
	exec(`INSERT INTO "user"(id,name,email)VALUES($1,'operator',$2)`, actor, util.UUIDToString(actor)+"@example.invalid")
	exec(`INSERT INTO workspace(id,name,slug,issue_prefix)VALUES($1,'preview',$2,'DMD')`, ws, util.UUIDToString(ws))
	exec(`INSERT INTO member(workspace_id,user_id,role) VALUES($1,$2,'owner')`, ws, actor)
	exec(`INSERT INTO project(id,workspace_id,title,status,priority) VALUES($1,$2,'preview','planned','none')`, project, ws)
	exec(`INSERT INTO project_resource(workspace_id,project_id,resource_type,resource_ref) VALUES($1,$2,'local_directory','{"daemon_id":"local-fixture","local_path":"/tmp/fixture","execution_mode":"in_place"}')`, ws, project)
	exec(`INSERT INTO issue(id,workspace_id,project_id,title,status,priority,creator_id,creator_type,number,position) VALUES($1,$2,$3,$5,'in_progress','none',$4,'member',3,1)`, issueID, ws, project, actor, title)
	exec(`INSERT INTO agent_runtime(id,workspace_id,daemon_id,name,runtime_mode,provider,status,device_info,metadata,last_seen_at,visibility,owner_id) VALUES($1,$2,'local-fixture','fixture','local','codex','online','test','{}',now(),'private',$3)`, runtime, ws, actor)
	objects := []ResourceObject{{ID: squad, Key: generalKey, Kind: "squad", Value: json.RawMessage(`{"handoff_mode":"direct"}`)}}
	for _, name := range names {
		id := dbid.NewV7()
		objects = append(objects, ResourceObject{ID: id, Key: name, Kind: "agent", Name: name})
		exec(`INSERT INTO agent(id,workspace_id,name,description,runtime_mode,runtime_config,runtime_id,visibility,owner_id)VALUES($1,$2,$3,'','local','{}',$4,'private',$5)`, id, ws, name, runtime, actor)
	}
	exec("INSERT INTO squad(id,workspace_id,name,leader_id,creator_id,handoff_mode) VALUES($1,$2,'test',$3,$4,'direct')", squad, ws, objects[1].ID, actor)
	for _, o := range objects {
		if o.Kind == "agent" {
			for _, suffix := range generalSkills[o.Key] {
				skill := dbid.NewV7()
				name := "gflight-speckit-general-" + suffix
				exec("INSERT INTO skill(id,workspace_id,name) VALUES($1,$2,$3)", skill, ws, name)
				exec("INSERT INTO agent_skill(agent_id,skill_id,enabled) VALUES($1,$2,true)", o.ID, skill)
				exec("INSERT INTO resource_binding(workspace_id,subscription_id,kind,package_key,object_id,upstream) VALUES($1,$2,'skill',$3,$4,'{}')", ws, sub, name, skill)
			}
			exec("INSERT INTO squad_member(squad_id,member_type,member_id,role) VALUES($1,'agent',$2,$3)", squad, o.ID, o.Key)
		}
		exec(`INSERT INTO resource_binding(workspace_id,subscription_id,kind,package_key,object_id,upstream)VALUES($1,$2,$3,$4,$5,'{}')`, ws, sub, o.Kind, o.Key, o.ID)
	}
	raw, _ := json.Marshal(objects)
	snap, err := SaveResourceSnapshot(ctx, q, ws, sub, dbid.NewV7(), map[string][]byte{"README.md": []byte("fixture")}, raw)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO resource_cycle(id,workspace_id,issue_id,generation)VALUES($1,$2,$3,1)`, cycle, ws, issueID)
	exec(`INSERT INTO resource_pin(workspace_id,cycle_id,subscription_id,snapshot_id,effective_sha256) SELECT $1,$2,$3,id,effective_sha256 FROM resource_snapshot WHERE workspace_id=$1 AND id=$4`, ws, cycle, sub, snap)
	issue, err := q.GetIssue(ctx, issueID)
	if err != nil {
		t.Fatal(err)
	}

	exec("UPDATE issue SET assignee_type='squad',assignee_id=$2 WHERE id=$1", issueID, squad)
	issue.AssigneeType = pgtype.Text{String: "squad", Valid: true}
	issue.AssigneeID = squad
	issues := NewIssueService(q, tx, events.New(), nil, svc)
	if !issues.requiresGeneralStart(ctx, issue) || issues.shouldEnqueueSquadLeaderOnAssign(ctx, issue) {
		t.Fatal("general assignment must wait for explicit start")
	}
	entry, err := svc.GeneralEntry(ctx, issue, actor)
	if err != nil || entry["available"] != true {
		t.Fatal(entry, err)
	}
	start := DemandRequest{Entry: "general", RequestID: "start", PMO: pmo, Branch: branch, SquadID: util.UUIDToString(squad)}
	missingPMO := start
	missingPMO.PMO = ""
	if _, err := svc.ChangeDemand(ctx, issue, actor, "start", missingPMO); err == nil {
		t.Fatal("new general demand accepted an empty PMO")
	}
	exec("UPDATE issue SET title='FD-404',description='' WHERE id=$1", issueID)
	if _, err := svc.ChangeDemand(ctx, issue, actor, "start", start); err == nil {
		t.Fatal("new general demand accepted only an identifier")
	}
	exec("UPDATE issue SET title=$2 WHERE id=$1", issueID, title)
	requirement := "Add a date filter with a clear button"
	start.RequirementText = &requirement
	for range 2 {
		if _, err = svc.ChangeDemand(ctx, issue, actor, "start", start); err != nil {
			t.Fatal("start", err)
		}
	}
	read := func() *demandRecord {
		d, e := demandRead(ctx, tx, ws, issueID, true, false)
		if e != nil {
			t.Fatal(e)
		}
		return d
	}
	if title == "历史无PMO恢复" {
		// Recreate the persisted shape of a pre-upgrade run, then resume with a new service instance.
		pmo, requirement = "", ""
		want = "general/" + util.UUIDToString(issueID)
		exec(`UPDATE demand_workspace SET pmo='',branch=$2,state=state #- '{general,requirement_text}' WHERE issue_id=$1`, issueID, want)
		svc = NewTaskService(q, tx, nil, events.New())
	}
	if want == "" {
		want = "general/" + util.UUIDToString(issueID)
	}
	if d := read(); d.Branch != want || d.PMO != pmo {
		t.Fatal(d.Branch, d.PMO)
	}
	snapshot := func() string {
		if disabled {
			return ""
		}
		var snapshot string
		if err := tx.QueryRow(ctx, "SELECT ended_at::text||frozen_facts::text FROM task_metric_outbox WHERE workspace_id=$1 AND issue_id=$2", ws, issueID).Scan(&snapshot); err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	omit := true
	tree := strings.Repeat("a", 40)
	inputs := strings.Repeat("b", 64)
	gate := "BLOCKED"
	question := true
	step := func(phase string) {
		t.Helper()
		d := read()
		if d.Phase != phase || !d.TaskID.Valid {
			t.Fatalf("expected %s got %s %s %s", phase, d.Phase, d.Status, d.BlockedReason)
		}
		task, e := q.GetAgentTask(ctx, d.TaskID)
		if e != nil {
			t.Fatal(e)
		}
		if e = PinTaskResources(ctx, tx, ws, task); e != nil {
			t.Fatal(e)
		}
		c, e := svc.ClaimDemand(ctx, ws, task, "local-fixture")
		if e != nil || !c.General {
			t.Fatal("claim", e)
		}
		if (requirement != "" && !strings.Contains(c.RequirementText, requirement)) || (title == "历史无PMO恢复" && (c.PMO != "" || c.RequirementText != "")) || c.Materials != nil {
			t.Fatal("general input must contain the requirement without frontend intake", c)
		}
		if _, e = svc.ClaimDemand(ctx, ws, task, "local-fixture"); e != ErrDemandConflict {
			t.Fatal("duplicate claim", e)
		}
		exec("UPDATE agent_task_queue SET started_at=clock_timestamp()-interval '2 seconds',status='running' WHERE id=$1", task.ID)
		report := func(outcome string, ev protocol.GeneralEvidence) {
			b, _ := json.Marshal(ev)
			r := protocol.DemandReport{DemandID: c.DemandID, TaskID: c.TaskID, Phase: phase, Epoch: c.Epoch, Revision: c.Revision, Round: c.Round, Attempt: c.Attempt, RunID: c.RunID, FeatureRel: c.FeatureRel, BaseSHA: strings.Repeat("a", 40), Outcome: outcome, Evidence: b, ResultDigest: resourceBlobDigest(b)}
			if outcome == "failed" {
				r.Reason = "candidate_changed"
			}
			if e = svc.ReportDemand(ctx, ws, "local-fixture", r); e != nil {
				t.Fatal(phase, outcome, e)
			}
		}
		ev := protocol.GeneralEvidence{Tree: tree, Inputs: inputs, Summary: "ok", Items: []protocol.GeneralItem{{ID: "ac"}}}
		if c.BaseSHA == "" {
			report("prepared", ev)
		}
		if question {
			ev.Question = "which scope?"
			question = false
		}
		switch phase {
		case "recheck":
			if drift {
				report("failed", protocol.GeneralEvidence{Docs: protocol.GeneralDocs{Spec: "changed", Plan: "existing"}})
				exec("UPDATE agent_task_queue SET completed_at=clock_timestamp(),status='failed' WHERE id=$1", task.ID)
				return
			}
		case "planning":
			if omit {
				omit = false
			} else {
				ev.Items[0].Task = "T1"
			}
		case "develop":
			tree = strings.Repeat("c", 40)
			ev.Tree = tree
			ev.DiffBytes = 4
			ev.DiffDigest = resourceBlobDigest([]byte("diff"))
			ev.Items[0] = protocol.GeneralItem{ID: "ac", Task: "T1", Result: "pass", Evidence: "verified"}
		case "review":
			ev.Isolated = true
			ev.Report = "findings\nGATE: " + gate
			ev.Review = &protocol.ReviewReceipt{TaskID: c.TaskID, Head: c.BaseSHA, Tree: tree, SpecDigest: inputs, Verdict: gate, Digest: resourceBlobDigest([]byte(ev.Report))}
		case "confirm":
			ev.DecisionID = c.DecisionID
		}
		report("completed", ev)
		report("completed", ev)
		if e = svc.finishGeneral(ctx, ws, d.ID); e != nil || read().Status == "awaiting_user" {
			t.Fatal("premature", e)
		}
		exec("UPDATE agent_task_queue SET completed_at=clock_timestamp(),status='completed' WHERE id=$1", task.ID)
		if missing && phase == "review" && gate == "PASS" && !read().State.General.TimingIncomplete {
			exec("UPDATE agent_task_queue SET started_at=NULL WHERE id=$1", task.ID)
			exec("DELETE FROM task_metric_event WHERE issue_id=$1 AND kind='run' AND data->>'id'=$2", issueID, c.TaskID)
			if e = svc.finishGeneral(ctx, ws, d.ID); e != nil || read().Status != "waiting_metrics" {
				t.Fatal("missing timing", e, read().Status)
			}
			deadline := read().State.General.MetricsDeadline
			if e = svc.finishGeneral(ctx, ws, d.ID); e != nil || deadline == nil || !deadline.Equal(*read().State.General.MetricsDeadline) {
				t.Fatal("deadline reset", e)
			}
			exec("UPDATE demand_workspace SET state=jsonb_set(state,'{general,metrics_deadline}',to_jsonb(clock_timestamp()-interval '1 second')) WHERE id=$1", d.ID)
		}
		if e = svc.finishGeneral(ctx, ws, d.ID); e != nil {
			t.Fatal(phase, "completion", e)
		}
	}
	decide := func(choice, kind string) {
		d := read()
		req := DemandRequest{Entry: "general", DemandID: util.UUIDToString(d.ID), Revision: d.Revision, Choice: choice, RevisionKind: kind, Note: "details", QuestionID: d.State.QuestionID, Round: d.Round, CandidateTree: tree, RunID: util.UUIDToString(d.RunID), ReportDigest: d.State.General.ReportDigest, RequestID: choice + kind}
		if choice == "revise" {
			if _, e := svc.ChangeDemand(ctx, issue, dbid.NewV7(), "decision", req); e != ErrDemandForbidden {
				t.Fatal("wrong actor", e)
			}
			for _, bad := range []string{"", "unknown", "defect"} {
				invalid := req
				invalid.RevisionKind = bad
				if bad == "defect" {
					invalid.Note = " "
				}
				if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", invalid); e != ErrDemandInvalid {
					t.Fatal("invalid revision", e)
				}
			}
		}
		if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", req); e != nil {
			t.Fatal(choice, e)
		}
		if kind == "defect" {
			req.RevisionKind = "requirement"
			if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", req); e != ErrDemandConflict {
				t.Fatal("changed replay", e)
			}
		}
	}
	closeIssue := func() {
		d := read()
		status, result := "cancelled", "cancelled"
		if title == "外部完成" {
			status, result = "done", "closed_externally"
		}
		exec("UPDATE issue SET status=$2 WHERE id=$1", issueID, status)
		for range 2 {
			if e := svc.finishGeneral(ctx, ws, d.ID); e != nil {
				t.Fatal(e)
			}
		}
		if got := read(); got.Status != "released" || got.TaskID.Valid || got.State.AcceptanceResult != result {
			t.Fatal("directory still reserved", got.Status)
		}
		if d.TaskID.Valid {
			task, e := q.GetAgentTask(ctx, d.TaskID)
			if e != nil || !task.CompletedAt.Valid {
				t.Fatal("task still active", e)
			}
		}
	}
	if title == "取消执行" {
		closeIssue()
		return
	}
	step("product")
	if title == "取消澄清" || title == "外部完成" {
		closeIssue()
		return
	}
	if !svc.WaitingForDemandAnswer(ctx, db.Issue{ID: issueID, WorkspaceID: ws, Status: "awaiting_confirmation"}) {
		t.Fatal("comment should not answer")
	}
	exec("UPDATE agent_skill SET enabled=false WHERE agent_id=$1", objects[2].ID)
	decide("answer", "")
	blocked := read()
	if blocked.Status != "blocked" || blocked.TaskID.Valid {
		t.Fatal("disabled role dispatched")
	}
	exec("UPDATE agent_skill SET enabled=true WHERE agent_id=$1", objects[2].ID)
	if _, err := svc.ChangeDemand(ctx, issue, actor, "resume", DemandRequest{Entry: "general", Revision: blocked.Revision, DemandID: util.UUIDToString(blocked.ID), RequestID: "resume"}); err != nil {
		t.Fatal("resume", err)
	}
	if read().RunID != blocked.RunID {
		t.Fatal("run replaced on resume")
	}
	step("product")
	step("planning")
	step("planning")
	step("develop")
	step("review")
	gate = "PASS"
	step("develop")
	step("review")
	if missing {
		if read().Phase != "recheck" {
			t.Fatal("expected fresh candidate check")
		}
		step("recheck")
		if drift {
			d := read()
			if d.Phase != "product" || d.Status != "blocked" || d.State.Review != nil {
				t.Fatal("stale review accepted", d.Status, d.Phase)
			}
			var frozen bool
			if err := tx.QueryRow(ctx, "SELECT frozen_facts IS NOT NULL FROM task_metric_outbox WHERE issue_id=$1", issueID).Scan(&frozen); err != nil || frozen {
				t.Fatal("premature freeze", err)
			}
			return
		}
	}
	if read().Phase != "self_test" {
		t.Fatal("not awaiting self test")
	}
	if title == "取消自测" {
		closeIssue()
		return
	}
	first := snapshot()
	r := protocol.TaskMetricsRequest{Mode: "auto", Target: strings.Repeat("a", 64), Developer: "owner"}
	apply := func(c MetricClaim, op, result, reason string) {
		t.Helper()
		req := r
		req.Lease, req.Digest, req.Revision = c.Lease, c.Digest, c.Revision
		req.Result, req.Reason = result, reason
		if result == "sent" {
			req.Record = "record-1"
		}
		if e := ApplyMetric(ctx, tx, ws, issueID, op, req); e != nil {
			t.Fatal(op, result, e)
		}
	}
	var digest string
	if !disabled {
		claims, e := ClaimMetrics(ctx, tx, ws, nil, r)
		if e != nil || len(claims) != 1 {
			t.Fatal("first claim", e, claims)
		}
		c := claims[0]
		digest = c.Digest
		apply(c, "intent", "", "")
		apply(c, "dispatch", "", "")
		apply(c, "receipt", "retry", "unknown_write")
	}

	decide("revise", "defect")
	step("develop")
	step("review")
	decide("revise", "requirement")
	step("product")
	step("planning")
	step("develop")
	step("review")
	decide("accept", "")
	step("confirm")
	if read().Status != "released" {
		t.Fatal("not released")
	}
	if first != snapshot() {
		t.Fatal("first snapshot changed")
	}
	final := read()
	if rows := final.State.General.Evidence; len(rows) != 1 || rows[0].Task != "T1" || rows[0].Result != "pass" {
		t.Fatal(rows)
	}
	t.Logf("run=%s branch=%s tree=%s report=%s status=%s steps=%d", util.UUIDToString(final.RunID), final.Branch, final.State.CandidateTree, final.State.General.ReportDigest, final.Status, len(final.State.General.History))

	exec("UPDATE task_metric_outbox SET lease_until=now()-interval '1 hour' WHERE issue_id=$1", issueID)
	claims, e := ClaimMetrics(ctx, tx, ws, nil, r)
	if disabled {
		if e != nil || len(claims) != 0 {
			t.Fatal("metrics disabled", e, claims)
		}
		return
	}
	if missing && (!final.State.General.TimingIncomplete || !strings.Contains(first, "timing_incomplete")) {
		t.Fatal("missing timing flag")
	}
	if e != nil || len(claims) != 1 || claims[0].WorkflowVersion != generalVersion {
		var detail string
		tx.QueryRow(ctx, "SELECT status || coalesce(last_error,'') FROM task_metric_outbox WHERE workspace_id=$1 AND issue_id=$2", ws, issueID).Scan(&detail)
		t.Fatal(e, claims, detail)
	}
	if !claims[0].Verify || claims[0].Digest != digest {
		t.Fatal("unknown write must verify original claim")
	}
	apply(claims[0], "receipt", "sent", "")
	apply(claims[0], "receipt", "sent", "")
	if again, err := ClaimMetrics(ctx, tx, ws, nil, r); err != nil || len(again) != 0 {
		t.Fatal("repeated delivery", again, err)
	}
	var fields map[string]any
	if json.Unmarshal(claims[0].Snapshot, &fields) != nil || fields["执行结果"] != "待自测" || fields["分支"] != want || (pmo == "" && fields["PMO"] != "FD-404") || (pmo != "" && fields["PMO"] != pmo) || (fields["代码审查员耗时"] == nil) != missing {
		t.Fatal(fields)
	}
}
