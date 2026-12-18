package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestTaskMetricsLifecycle(t *testing.T) {
	ctx := t.Context()
	tx, err := sharedTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	ws, actor, issueID, project, runtime := dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("SET LOCAL multica.metrics=on")
	exec(`INSERT INTO "user"(id,name,email)VALUES($1,'operator',$2)`, actor, util.UUIDToString(actor)+"@example.invalid")
	exec(`INSERT INTO workspace(id,name,slug,issue_prefix)VALUES($1,'preview',$2,'DMD')`, ws, util.UUIDToString(ws))
	exec(`INSERT INTO member(workspace_id,user_id,role) VALUES($1,$2,'owner')`, ws, actor)
	exec(`INSERT INTO project(id,workspace_id,title,status,priority) VALUES($1,$2,'preview','planned','none')`, project, ws)
	exec(`INSERT INTO project_resource(workspace_id,project_id,resource_type,resource_ref) VALUES($1,$2,'local_directory','{"daemon_id":"local-fixture","local_path":"/tmp/fixture","execution_mode":"worktree"}')`, ws, project)
	exec(`INSERT INTO issue(id,workspace_id,project_id,title,status,priority,creator_id,creator_type,number,position) VALUES($1,$2,$3,'preview','in_progress','none',$4,'member',3,1)`, issueID, ws, project, actor)
	exec(`INSERT INTO agent_runtime(id,workspace_id,daemon_id,name,runtime_mode,provider,status,device_info,metadata,last_seen_at,visibility,owner_id) VALUES($1,$2,'local-fixture','fixture','local','codex','online','test','{}',now(),'private',$3)`, runtime, ws, actor)
	id, name := dbid.NewV7(), "Test"
	exec(`INSERT INTO agent(id,workspace_id,name,description,runtime_mode,runtime_config,runtime_id,visibility,owner_id)VALUES($1,$2,$3,'','local','{}',$4,'private',$5)`, id, ws, name, runtime, actor)
	exec("INSERT INTO agent_task_queue(agent_id,runtime_id,issue_id,status,priority,started_at,completed_at) VALUES($1,$2,$3,'completed',0,now()-interval '1 minute',now())", id, runtime, issueID)
	status := func(s string) { exec("UPDATE issue SET status=$2 WHERE id=$1", issueID, s) }
	r := protocol.TaskMetricsRequest{Target: strings.Repeat("a", 64), Developer: "owner"}
	claim := func(n int) []MetricClaim {
		t.Helper()
		rows, e := ClaimMetrics(ctx, tx, ws, nil, r)
		if e != nil || len(rows) != n {
			t.Fatalf("claim %v %d", e, len(rows))
		}
		return rows
	}
	exec("SAVEPOINT self_test")
	status("awaiting_confirmation")
	claim(0)
	status("pending_self_test")
	status("in_progress")
	exec("UPDATE issue SET title='later' WHERE id=$1", issueID)
	status("done")
	frozen := claim(1)[0]
	if !strings.Contains(string(frozen.Snapshot), "待自测") || strings.Contains(string(frozen.Snapshot), "later") {
		t.Fatal(string(frozen.Snapshot))
	}
	status("cancelled")
	claim(0)
	exec("ROLLBACK TO SAVEPOINT self_test")
	claim(0)
	exec("INSERT INTO issue_status(workspace_id,key,name,category,color,position) VALUES($1,'abandoned','Abandoned','closed','#123456',1)", ws)
	status("done")
	previous := claim(1)[0]
	exec(`INSERT INTO task_message(task_id,seq,type,tool,call_id,created_at)
 SELECT t.id,m.seq,m.kind,m.tool,m.call,t.started_at+m.seconds*interval '1 second'
 FROM agent_task_queue t CROSS JOIN (VALUES
 (1,'tool_use','request_user_input','u',10),(2,'tool_use','AskUserQuestion','v',15),
 (3,'tool_result',NULL,'u',25),(4,'tool_result','AskUserQuestion','v',40),
 (5,'tool_use','shell','s',42),(6,'tool_result','shell','s',58),
 (7,'tool_use','askuserquestion','incomplete',59)) AS m(seq,kind,tool,call,seconds)
 WHERE t.issue_id=$1`, issueID)
	status("abandoned")
	r.Since = time.Now().Add(time.Hour).UnixMilli()
	claim(0)
	r.Since = 0
	c := claim(1)[0]
	claim(0)
	if previous.Revision >= c.Revision || !strings.Contains(string(c.Snapshot), "取消") || !strings.Contains(string(c.Snapshot), `"Agent累计执行耗时":0.5`) {
		t.Fatal(string(c.Snapshot))
	}
	r.Lease, r.Revision, r.Digest = c.Lease, c.Revision, c.Digest
	status("cancelled")
	if err := ApplyMetric(ctx, tx, ws, issueID, "intent", r); err != nil {
		t.Fatal("same category invalidated reservation", err)
	}
	status("in_progress")
	if ApplyMetric(ctx, tx, ws, issueID, "dispatch", r) == nil {
		t.Fatal("reopened issue authorized")
	}
	if ApplyMetric(ctx, tx, ws, issueID, "intent", r) == nil {
		t.Fatal("stale lease")
	}
	status("done")
	c = claim(1)[0]
	r.Lease, r.Revision, r.Digest = c.Lease, c.Revision, c.Digest
	if err := ApplyMetric(ctx, tx, ws, issueID, "intent", r); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE task_metric_outbox SET preview=true WHERE issue_id=$1", issueID)
	if ApplyMetric(ctx, tx, ws, issueID, "dispatch", r) == nil {
		t.Fatal("preview dispatched")
	}
	exec("UPDATE task_metric_outbox SET preview=false WHERE issue_id=$1", issueID)
	if err := ApplyMetric(ctx, tx, ws, issueID, "dispatch", r); err != nil {
		t.Fatal(err)
	}
	if ApplyMetric(ctx, tx, ws, issueID, "dispatch", r) == nil {
		t.Fatal("duplicate dispatch")
	}
	r.Result = "rejected"
	if err := ApplyMetric(ctx, tx, ws, issueID, "receipt", r); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE task_metric_outbox SET lease_until=now()-interval '1 minute' WHERE issue_id=$1", issueID)
	c = claim(1)[0]
	if c.Verify {
		t.Fatal("explicit rejection must allow retry")
	}
	if ApplyMetric(ctx, tx, ws, issueID, "receipt", r) == nil {
		t.Fatal("stale rejection")
	}
	r.Lease, r.Revision, r.Digest = c.Lease, c.Revision, c.Digest
	for _, op := range []string{"intent", "dispatch"} {
		if err := ApplyMetric(ctx, tx, ws, issueID, op, r); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE task_metric_outbox SET lease_until=now()-interval '1 minute' WHERE issue_id=$1", issueID)
	c = claim(1)[0]
	if !c.Verify {
		t.Fatal("lost intent")
	}
	r.Lease, r.Digest, r.Record, r.Result = c.Lease, c.Digest, util.UUIDToString(issueID), "sent"
	for range 2 {
		if err := ApplyMetric(ctx, tx, ws, issueID, "receipt", r); err != nil {
			t.Fatal(err)
		}
	}
	status("in_progress")
	status("done")
	claim(0)
}

func TestTaskMetricsAggregation(t *testing.T) {
	if _, err := MetricSnapshot(db.TaskMetricOutbox{}, []db.ListMetricFactsRow{{Kind: "conflict", Data: []byte("{}")}}, "", ""); err != errMetricReplay {
		t.Fatal("unverified replay")
	}
	start := time.Now().UTC()
	var facts []db.ListMetricFactsRow
	add := func(kind string, f metricFact) {
		b, e := json.Marshal(f)
		if e != nil {
			t.Fatal(e)
		}
		facts = append(facts, db.ListMetricFactsRow{Kind: kind, Data: b})
	}
	run := func(id, role string, minutes int) {
		add("run", metricFact{ID: id, Exec: id, Role: role, Start: start, End: start.Add(time.Duration(minutes) * time.Minute)})
	}
	run("a", "developer", 18)
	run("b", "senior", 4)
	run("c", "custom", 6)
	for _, w := range [][2]int{{2, 9}, {1, 4}, {3, 6}} {
		add("interval", metricFact{ID: "a", Start: start.Add(time.Duration(w[0]) * time.Minute), End: start.Add(time.Duration(w[1]) * time.Minute)})
	}
	check := func(expected map[string]any) {
		t.Helper()
		fields, e := MetricSnapshot(db.TaskMetricOutbox{}, facts, "", "https://example.invalid/browse/")
		if e != nil {
			t.Fatal(e)
		}
		for key, value := range expected {
			if fields[key] != value {
				t.Errorf("%s got %v want %v", key, fields[key], value)
			}
		}
	}
	check(map[string]any{"开发工程师耗时": 14.0, "Agent累计执行耗时": 20.0, "Agent执行总次数": 3, "Review轮数": 0, "开发者": nil})
	run("d", "review", 1)
	run("e", "review", 1)
	add("run", metricFact{ID: "f", Retry: "e", Role: "review", Start: start})
	run("g", "manual-test", 2)
	add("run", metricFact{ID: "h", Role: "ui-test", Start: start.Add(time.Minute), End: start.Add(4 * time.Minute)})
	for _, reason := range []string{"environment", "directory", "review_limit"} {
		add("state", metricFact{Status: "blocked"})
		add("demand", metricFact{Status: "blocked", Reason: reason, PMO: "FD-123"})
		add("state", metricFact{Status: "in_progress"})
		add("demand", metricFact{Status: "active"})
	}
	check(map[string]any{"Review轮数": 2, "代码审查员耗时": nil, "Agent累计执行耗时": nil, "验收员耗时": 5.0, "验证方式": "UI 自动化", "阻塞次数": 3, "阻塞原因": "环境异常×2、Review 未通过×1", "需求": "https://example.invalid/browse/FD-123"})
}

func TestTaskMetricsWorkspaces(t *testing.T) {
	ctx := t.Context()
	tx, err := sharedTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := tx.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec("SET LOCAL multica.metrics=on")
	actor := dbid.NewV7()
	exec(`INSERT INTO "user"(id,name,email)VALUES($1,'operator',$2)`, actor, util.UUIDToString(actor)+"@example.invalid")
	seen := map[string]bool{}
	for range 2 {
		ws, project, other, runtime := dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
		exec(`INSERT INTO workspace(id,name,slug,issue_prefix)VALUES($1,'test',$2,'MET')`, ws, util.UUIDToString(ws))
		exec(`INSERT INTO project(id,workspace_id,title,status,priority) VALUES($1,$2,'test','planned','none'),($3,$2,'test','planned','none')`, project, ws, other)
		exec(`INSERT INTO agent_runtime(id,workspace_id,daemon_id,name,runtime_mode,provider,status,device_info,metadata,last_seen_at,visibility,owner_id) VALUES($1,$2,$3,'fixture','local','codex','online','test','{}',now(),'private',$4)`, runtime, ws, util.UUIDToString(runtime), actor)
		agent := dbid.NewV7()
		exec(`INSERT INTO agent(id,workspace_id,name,description,runtime_mode,runtime_config,runtime_id,visibility,owner_id)VALUES($1,$2,'fixture','','local','{}',$3,'private',$4)`, agent, ws, runtime, actor)
		for n := 1; n <= 6; n++ {
			id := dbid.NewV7()
			p := project
			if n == 5 {
				p = other
			}
			exec(`INSERT INTO issue(id,workspace_id,project_id,title,status,priority,creator_id,creator_type,number,position) VALUES($1,$2,$3,'same','in_progress','none',$4,'member',$5,1)`, id, ws, p, actor, n)
			if n == 6 {
				exec(`INSERT INTO demand_workspace(workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,pmo,branch,owner,preview) VALUES ($1,$2,$3,$4,gen_random_uuid(),'fixture',gen_random_uuid(),'FD-1','FD-1','flash',true)`, ws, id, p, actor)
			}
			for range n - 1 {
				task := dbid.NewV7()
				exec(`INSERT INTO agent_task_queue(id,agent_id,runtime_id,issue_id,status,priority,started_at) VALUES($1,$2,$3,$4,'running',0,now()-interval '1 minute')`, task, agent, runtime, id)
				exec(`UPDATE agent_task_queue SET status='completed',completed_at=now(),result='{"metrics_repository":"sample"}',branch_name='feature' WHERE id=$1`, task)
			}
			exec("UPDATE issue SET status='done' WHERE id=$1", id)
		}
		r := protocol.TaskMetricsRequest{Target: strings.Repeat("a", 64)}
		for i, hidden := range [][]pgtype.UUID{{other}, nil} {
			rows, e := ClaimMetrics(ctx, tx, ws, hidden, r)
			if e != nil || len(rows) != []int{4, 1}[i] {
				t.Fatalf("visibility: %d %v", len(rows), e)
			}
			for _, row := range rows {
				if seen[row.Issue] {
					t.Fatal("duplicate")
				}
				seen[row.Issue] = true
				if i == 1 && (!strings.Contains(string(row.Snapshot), `"仓库":"sample"`) || !strings.Contains(string(row.Snapshot), `"Agent执行总次数":4`)) {
					t.Fatal(string(row.Snapshot))
				}
			}
		}
	}
	if len(seen) != 10 {
		t.Fatal(len(seen))
	}
}
