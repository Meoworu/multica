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
	exec(`INSERT INTO demand_workspace(workspace_id,project_id,issue_id,actor_id,resource_id,daemon_id,subscription_id,pmo,branch,owner)
VALUES($1,$2,$3,$4,gen_random_uuid(),'test',gen_random_uuid(),'FD-777','dev','flash')`, ws, project, issueID, actor)
	exec(`UPDATE task_metric_event SET data=data-'pmo' WHERE issue_id=$1 AND kind='demand'`, issueID)
	status("awaiting_confirmation")
	claim(0)
	status("pending_self_test")
	status("in_progress")
	exec("UPDATE issue SET title='later' WHERE id=$1", issueID)
	status("done")
	frozen := claim(1)[0]
	if !strings.Contains(string(frozen.Snapshot), "FD-777") || !strings.Contains(string(frozen.Snapshot), "待自测") || strings.Contains(string(frozen.Snapshot), "later") {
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
	exec("SAVEPOINT legacy")
	r.Mode = "auto"
	for _, state := range []string{"held", "verify"} {
		exec("UPDATE task_metric_outbox SET status=$2,lease_id=NULL,lease_until=NULL WHERE issue_id=$1", issueID, state)
		target := r.Target
		r.Target = strings.Repeat("b", 64)
		claim(0)
		r.Target = target
		if next := claim(1)[0]; next.Verify || next.Digest != c.Digest {
			t.Fatal("legacy recovery", state)
		}
		exec("ROLLBACK TO legacy")
	}
	r.Mode = ""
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

func TestMetricManualRecovery(t *testing.T) {
	ctx := t.Context()
	tx, err := sharedTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	ws, id, actor := dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("SET LOCAL multica.metrics=on")
	exec("INSERT INTO workspace(id,name,slug,issue_prefix)VALUES($1,'report',$2,'MET')", ws, util.UUIDToString(ws))
	exec("INSERT INTO issue(id,workspace_id,title,status,priority,creator_id,creator_type,number,position) VALUES($1,$2,'test','done','none',$3,'member',3,1)", id, ws, actor)
	r := protocol.TaskMetricsRequest{Mode: "manual", Target: strings.Repeat("b", 64)}
	candidates, err := MetricCandidates(ctx, tx, ws, nil, r)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("candidates %v %v", candidates, err)
	}
	r.Members = candidates
	for range 100 {
		claims, e := ClaimMetrics(ctx, tx, ws, nil, r)
		if e != nil || len(claims) != 1 {
			t.Fatal(e)
		}
		c := claims[0]
		r.Lease, r.Digest, r.Revision = c.Lease, c.Digest, c.Revision
		r.Result, r.Reason = "retry", "missing_pmo"
		if e = ApplyMetric(ctx, tx, ws, id, "receipt", r); e != nil {
			t.Fatal(e)
		}
	}
	var failures int
	if err := tx.QueryRow(ctx, "SELECT failure_count FROM task_metric_outbox WHERE workspace_id=$1 AND issue_id=$2", ws, id).Scan(&failures); err != nil || failures != 100 {
		t.Fatal(failures, err)
	}
	for _, hours := range []int{719, 720, 721, 0} {
		exec("UPDATE task_metric_outbox SET queued_at=now()-make_interval(hours=>$2) WHERE workspace_id=$1", ws, hours)
		usage, e := metricUsage(ctx, tx, ws, nil)
		if e != nil || usage["warning"] != (hours >= 720) {
			t.Fatal(hours, usage, e)
		}
	}
	for i := range 2 {
		claims, err := ClaimMetrics(ctx, tx, ws, nil, r)
		if err != nil || len(claims) != 1 {
			t.Fatalf("claims %v %v", claims, err)
		}
		c := claims[0]
		if i == 1 && c.WriteMode != "minimal" {
			t.Fatal("missing fallback")
		}
		if more, e := ClaimMetrics(ctx, tx, ws, nil, r); e != nil || len(more) != 0 {
			t.Fatal("double claim", e)
		}
		r.Lease, r.Digest, r.Revision = c.Lease, c.Digest, c.Revision
		for _, op := range []string{"intent", "dispatch"} {
			if e := ApplyMetric(ctx, tx, ws, id, op, r); e != nil {
				t.Fatal(op, e)
			}
		}
		r.Result, r.Reason = "retry", "unknown_write"
		if i == 1 {
			r.Result, r.Reason = "sent", ""
		}
		if err := ApplyMetric(ctx, tx, ws, id, "receipt", r); err != nil {
			t.Fatal(err)
		}
	}
	if more, e := MetricCandidates(ctx, tx, ws, nil, r); e != nil || len(more) != 0 {
		t.Fatal("sent candidate", e)
	}
}

func TestMetricRetentionBoundaries(t *testing.T) {
	ctx := t.Context()
	tx, err := sharedTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	ws := dbid.NewV7()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("SET LOCAL multica.metrics=on")
	exec("INSERT INTO workspace(id,name,slug,issue_prefix)VALUES($1,'report',$2,'MET')", ws, util.UUIDToString(ws))
	exec(`INSERT INTO issue(id,workspace_id,title,status,priority,creator_id,creator_type,number,position)
 SELECT gen_random_uuid(),$1,'test','done','none',gen_random_uuid(),'member',g,g FROM generate_series(1,1006) g`, ws)
	exec(`UPDATE task_metric_outbox o SET status='sent',sent_at=now()-interval '168 hours'+case when i.number=1001 then interval '1 minute' else interval '0' end,snapshot='{}',frozen_facts='[]',digest='ok'
 FROM issue i WHERE i.id=o.issue_id AND o.workspace_id=$1 AND i.number<=1001`, ws)
	exec(`UPDATE task_metric_outbox o SET status='retry',failure_since=now()-interval '720 hours'-case when i.number=1002 then interval '0' else interval '1 second' end,write_uncertain=i.number=1003,lease_id=case when i.number=1004 then gen_random_uuid() end,lease_until=now()+interval '10 minutes'
 FROM issue i WHERE i.id=o.issue_id AND o.workspace_id=$1 AND i.number BETWEEN 1002 AND 1005`, ws)
	var total int64
	for range 11 {
		n, e := pruneSent(ctx, tx, ws)
		if e != nil {
			t.Fatal(e)
		}
		total += n
	}
	if total != 1000 {
		t.Fatal(total)
	}
	candidates, err := CleanupCandidates(ctx, tx, ws, nil)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("cleanup: %v %v", candidates, err)
	}
	exec("SAVEPOINT claimed")
	exec("UPDATE task_metric_outbox SET lease_id=gen_random_uuid(),lease_until=now()+interval '1 minute' WHERE workspace_id=$1 AND issue_id=$2", ws, candidates[0].Issue)
	if n, err := DiscardMetrics(ctx, tx, ws, nil, candidates); err != nil || n != 0 {
		t.Fatal("discarded active lease", n, err)
	}
	exec("UPDATE task_metric_outbox SET lease_id=NULL,last_attempt_at=now() WHERE workspace_id=$1 AND issue_id=$2", ws, candidates[0].Issue)
	if n, err := DiscardMetrics(ctx, tx, ws, nil, candidates); err != nil || n != 0 {
		t.Fatal("discarded changed attempt", n, err)
	}
	exec("ROLLBACK TO claimed")
	n, err := DiscardMetrics(ctx, tx, ws, nil, candidates)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	n, err = DiscardMetrics(ctx, tx, ws, nil, candidates)
	if err != nil || n != 0 {
		t.Fatal(n, err)
	}
	exec(`UPDATE issue SET status='in_progress' WHERE workspace_id=$1`, ws)
	var receipts, details, discarded int
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE sent_at IS NOT NULL AND digest='ok' AND snapshot IS NULL AND frozen_facts IS NULL),
 count(*) FILTER(WHERE snapshot IS NOT NULL),count(*) FILTER(WHERE status='discarded') FROM task_metric_outbox WHERE workspace_id=$1`, ws).Scan(&receipts, &details, &discarded)
	if err != nil || receipts != 1000 || details != 1 || discarded != 1 {
		t.Fatal(receipts, details, discarded, err)
	}
	var events int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM task_metric_event e JOIN task_metric_outbox o USING(workspace_id,issue_id)
 WHERE o.workspace_id=$1 AND (o.status='discarded' OR o.sent_at<=now()-interval '168 hours')`, ws).Scan(&events); err != nil || events != 0 {
		t.Fatal(events, err)
	}
}

func TestMetricMaintenanceResumesAfterContention(t *testing.T) {
	ctx := t.Context()
	pool := sharedTestPool(t)
	ws, other := dbid.NewV7(), dbid.NewV7()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO workspace(id,name,slug,issue_prefix)VALUES($1,'maintenance',$2,'MET')", ws, util.UUIDToString(ws))
	defer exec("DELETE FROM workspace WHERE id=$1", ws)
	defer exec("DELETE FROM task_metric_maintenance WHERE workspace_id=$1", ws)
	defer exec("DELETE FROM task_metric_outbox WHERE workspace_id IN ($1,$2)", ws, other)
	for _, id := range []pgtype.UUID{ws, other} {
		exec("INSERT INTO task_metric_outbox(workspace_id,issue_id,title,status,created_at,sent_at) VALUES($1,$2,'test','sent',now(),now()-interval '8 days')", id, dbid.NewV7())
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT issue_id FROM task_metric_outbox WHERE workspace_id=$1 FOR UPDATE", ws); err != nil {
		t.Fatal(err)
	}
	if err = maintainMetrics(ctx, pool, ws); err != ErrMetricConflict {
		t.Fatal("locked row incorrectly marked complete", err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = maintainMetrics(ctx, pool, ws); err != nil {
			t.Fatal(err)
		}
	}
	var cleared, untouched bool
	err = pool.QueryRow(ctx, "SELECT bool_and(title='') FILTER(WHERE workspace_id=$1),bool_and(title='test') FILTER(WHERE workspace_id=$2) FROM task_metric_outbox WHERE workspace_id IN ($1,$2)", ws, other).Scan(&cleared, &untouched)
	if err != nil || !cleared || !untouched {
		t.Fatal(cleared, untouched, err)
	}
}

// Compare the same visible page with and without the event storage scan.
// Keep the fixture in one transaction so benchmarks leave no workspace behind.
func BenchmarkMetricQueue(b *testing.B) {
	pool, err := openSharedTestPool()
	if err != nil {
		b.Skip(err)
	}
	ctx := b.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback(ctx)
	ws := dbid.NewV7()
	exec := func(sql string, args ...any) {
		b.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			b.Fatal(err)
		}
	}
	exec("SET LOCAL multica.metrics=on")
	exec("INSERT INTO workspace(id,name,slug,issue_prefix) VALUES($1,'benchmark',$2,'MET')", ws, util.UUIDToString(ws))
	exec(`INSERT INTO issue(id,workspace_id,title,status,priority,creator_id,creator_type,number,position)
 SELECT gen_random_uuid(),$1,'sample','done','none',gen_random_uuid(),'member',n,n FROM generate_series(1,5000) n`, ws)
	exec(`INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
 SELECT o.workspace_id,o.issue_id,'benchmark',n::text,'state','{"status":"in_progress"}'
 FROM task_metric_outbox o CROSS JOIN generate_series(1,10) n WHERE o.workspace_id=$1`, ws)
	for _, name := range []string{"full", "poll"} {
		b.Run(name, func(b *testing.B) {
			req := protocol.TaskMetricsRequest{Page: 1, SkipUsage: name == "poll"}
			for b.Loop() {
				q, err := MetricQueue(ctx, tx, ws, nil, req)
				if err != nil || q["total"] != float64(5000) {
					b.Fatalf("queue total=%v err=%v", q["total"], err)
				}
			}
		})
	}
}

func TestMetricIdentityAndReasons(t *testing.T) {
	for _, tc := range []struct{ title, pmo, want string }{
		{"新标题 FD-123", "PT-44", "PT-44"}, {"FD-447630", "", "FD-447630"}, {"任务", "", "任务"}, {"token=abc", "", ""}, {"FD-1 FD-2", "", "FD-1 FD-2"},
	} {
		data, _ := json.Marshal(metricFact{PMO: tc.pmo})
		facts := []db.ListMetricFactsRow{{Kind: "demand", Data: data}}
		for _, reason := range []string{"manual_spec_mismatch", "missing_acceptance_task", "token=abc"} {
			data, _ = json.Marshal(metricFact{Status: "blocked", Reason: reason})
			facts = append(facts, db.ListMetricFactsRow{Kind: "state", Data: data}, db.ListMetricFactsRow{Kind: "state", Data: data}, db.ListMetricFactsRow{Kind: "state", Data: []byte(`{"status":"waiting"}`)})
		}
		f, e := MetricSnapshot(db.TaskMetricOutbox{Title: tc.title}, facts, "", "https://example.invalid/")
		if e != nil || f["阻塞原因"] != "验收项无法定位规格×1、验收任务编号缺失×1、其他×1" || (tc.want != "" && f["PMO"] != tc.want) || (tc.want == "" && f["PMO"] != nil) || (f["需求"] != nil) != metricPMO.MatchString(tc.want) {
			t.Errorf("%s: %v %v", tc.title, f, e)
		}
	}
}

func TestMetricRunReasonScope(t *testing.T) {
	for _, tc := range []struct {
		round      int
		task, want string
	}{
		{1, "t", "验收任务编号缺失×1"}, {2, "t", "其他×1"}, {1, "x", "其他×1"},
	} {
		var facts []db.ListMetricFactsRow
		for _, f := range []metricFact{{ID: "t", Run: "r", Round: 1, Reason: "missing_acceptance_task"}, {ID: tc.task, Run: "r", Round: tc.round, Status: "blocked"}} {
			kind := "run"
			if f.Status != "" {
				kind = "demand"
			}
			data, _ := json.Marshal(f)
			facts = append(facts, db.ListMetricFactsRow{Kind: kind, Data: data})
		}
		got, err := MetricSnapshot(db.TaskMetricOutbox{}, facts, "", "")
		if err != nil || got["阻塞原因"] != tc.want {
			t.Fatal(got, err)
		}
	}
}
