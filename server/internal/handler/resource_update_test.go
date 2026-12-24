package handler

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/service/resourcetest"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func installResourceFixture(t *testing.T) (string, string) {
	t.Helper()
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	op := resourceInstallPost(t, ws, "prepare", source, 200)
	r := resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(op["operation_id"], resourcetest.Build(resourcetest.Multi)), 200)
	if r["state"] != "applied" {
		t.Fatal(r)
	}
	return ws, r["subscription_id"].(string)
}

func checkResourceFixture(t *testing.T, ws, id string, revision int, automatic bool, v resourcetest.Variant, status int) map[string]any {
	t.Helper()
	start := resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": revision, "automatic": automatic}, 200)
	body := resourceInstallCandidate(start["operation_id"], resourcetest.Build(v))
	body["git_commit"] = strings.Repeat("b", 40)
	return resourceInstallPost(t, ws, "evaluate", body, status)
}
func TestResourceUpdate(t *testing.T) {
	ws, id := installResourceFixture(t)
	if v := checkResourceFixture(t, ws, id, 1, true, resourcetest.Multi, 200); v["state"] != "unchanged" {
		t.Fatal(v)
	}
	if failure := checkResourceFixture(t, ws, id, 1, true, resourcetest.BadDigest, 422); failure["path"] != resourcetest.Script || failure["code"] != "digest_mismatch" {
		t.Fatal(failure)
	}
	if v := checkResourceFixture(t, ws, id, 1, true, resourcetest.ScriptUpdate, 200); v["state"] != "applied" {
		t.Fatal(v)
	}
	if dbfx.Count(t, `SELECT count(*) FROM resource_install WHERE workspace_id=$1`, ws) != 2 {
		t.Fatal("install history")
	}
	if dbfx.Count(t, `SELECT count(*) FROM skill_file f JOIN skill s ON s.id=f.skill_id WHERE s.workspace_id=$1 AND f.content LIKE '%// B%'`, ws) != 1 {
		t.Fatal("missing updated script")
	}
	resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": 1}, 409)
}
func TestResourceManualUpdate(t *testing.T) {
	ws, id := installResourceFixture(t)
	response := checkResourceFixture(t, ws, id, 1, false, resourcetest.ScriptUpdate, 200)
	if response["state"] != "pending" {
		t.Fatal(response)
	}
	preview, _ := json.Marshal(response["changes"])
	if !strings.Contains(string(preview), "sample/todo · todo → Reader") {
		t.Fatalf("workflow preview: %s", preview)
	}
	response["decision"] = "apply"
	for range 2 {
		r := newRequest("POST", resourceTestRoute+"/"+id+"/decision", response)
		r.Header.Set("X-Workspace-ID", ws)
		w := httptest.NewRecorder()
		testHandler.EvaluateResourceSubscription(w, r)
		var result map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["state"] != "applied" {
			t.Fatal(w.Body.String())
		}
	}
	if dbfx.Count(t, `SELECT count(*) FROM resource_install WHERE workspace_id=$1`, ws) != 2 {
		t.Fatal("not idempotent")
	}
}

func TestResourceKeepAndManualCheck(t *testing.T) {
	ws, id := installResourceFixture(t)
	pending := checkResourceFixture(t, ws, id, 1, true, resourcetest.Single, 200)
	if pending["state"] != "pending" {
		t.Fatal(pending)
	}
	pending["decision"] = "keep"
	resourceInstallPost(t, ws, "evaluate", pending, 200)
	resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": 2, "automatic": true}, 409)
	manual := checkResourceFixture(t, ws, id, 2, false, resourcetest.ScriptUpdate, 200)
	manual["decision"] = "apply"
	resourceInstallPost(t, ws, "evaluate", manual, 200)
	if dbfx.Count(t, "SELECT count(*) FROM resource_subscription WHERE workspace_id=$1 AND NOT auto_update AND revision=3", ws) != 1 {
		t.Fatal("manual update changed the switch")
	}
}

func TestResourceSwitchBranch(t *testing.T) {
	for _, variant := range []resourcetest.Variant{resourcetest.Multi, resourcetest.ScriptUpdate} {
		ws, id := installResourceFixture(t)
		prepare := func(branch string, automatic bool, status int) map[string]any {
			return resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": 1, "branch": branch, "automatic": automatic}, status)
		}
		prepare("../bad", false, 422)
		prepare("release/test", true, 422)
		op := prepare("release/test", false, 200)
		if op["branch"] != "release/test" {
			t.Fatal(op)
		}
		body := resourceInstallCandidate(op["operation_id"], resourcetest.Build(variant))
		body["git_commit"] = strings.Repeat("c", 40)
		pending := resourceInstallPost(t, ws, "evaluate", body, 200)
		if pending["state"] != "pending" || pending["branch"] != "release/test" || dbfx.Count(t, "SELECT count(*) FROM resource_subscription WHERE workspace_id=$1 AND id=$2 AND branch='main' AND revision=1", ws, id) != 1 {
			t.Fatal(pending)
		}
		pending["decision"] = "apply"
		if got := resourceInstallPost(t, ws, "evaluate", pending, 200); got["state"] != "applied" {
			t.Fatal(got)
		}
		if dbfx.Count(t, "SELECT count(*) FROM resource_subscription s JOIN resource_install i ON i.id=s.current_install_id WHERE s.workspace_id=$1 AND s.id=$2 AND s.branch='release/test' AND s.auto_update AND s.revision=2 AND i.git_commit=$3", ws, id, body["git_commit"]) != 1 {
			t.Fatal("branch and install did not switch together")
		}
		next := resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": 2, "automatic": true}, 200)
		if next["branch"] != "release/test" {
			t.Fatal(next)
		}
	}
}

func TestResourceSwitchKeepsOriginalSubscription(t *testing.T) {
	for _, outcome := range []string{"git_failed", "cancelled", "invalid_package", "keep"} {
		t.Run(outcome, func(t *testing.T) {
			ws, id := installResourceFixture(t)
			op := resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": 1, "branch": "release/test"}, 200)
			candidate := resourceInstallCandidate(op["operation_id"], resourcetest.Build(resourcetest.ScriptUpdate))
			candidate["git_commit"] = strings.Repeat("b", 40)
			switch outcome {
			case "invalid_package":
				candidate["manifest"] = []byte("invalid")
				resourceInstallPost(t, ws, "evaluate", candidate, 422)
			case "keep":
				pending := resourceInstallPost(t, ws, "evaluate", candidate, 200)
				pending["decision"] = "keep"
				resourceInstallPost(t, ws, "evaluate", pending, 200)
			default:
				if outcome == "cancelled" {
					resourceInstallPost(t, ws, "evaluate", candidate, 200)
				}
				r := newRequest("POST", resourceTestRoute+"/result", map[string]any{"operation_id": op["operation_id"], "code": outcome})
				r.Header.Set("X-Workspace-ID", ws)
				w := httptest.NewRecorder()
				testHandler.ResourceResult(w, r)
				if w.Code != 200 {
					t.Fatal(w.Body.String())
				}
			}
			if dbfx.Count(t, `SELECT count(*) FROM resource_subscription WHERE workspace_id=$1 AND id=$2 AND branch='main' AND auto_update AND revision=1 AND check_result='installed' AND observed_commit=$3`, ws, id, strings.Repeat("a", 40)) != 1 {
				t.Fatal("attempted switch changed the active subscription")
			}
			if dbfx.Count(t, `SELECT count(*) FROM resource_check WHERE workspace_id=$1 AND id=$2 AND state IN ('checking','runtime','pending')`, ws, op["operation_id"]) != 0 {
				t.Fatal("abandoned switch still blocks checks")
			}
		})
	}
}

func TestResourceAnalysisInstall(t *testing.T) {
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	start := resourceInstallPost(t, ws, "prepare", source, 200)
	result := resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(start["operation_id"], resourcetest.Build(resourcetest.Analysis)), 200)
	if result["state"] != "applied" {
		t.Fatal(result)
	}
	id := result["subscription_id"].(string)
	const query = `SELECT count(*) FROM issue_workflow w JOIN resource_binding b ON b.workspace_id=w.workspace_id AND b.object_id=w.id AND b.kind='workflow'
 WHERE w.workspace_id=$1 AND b.subscription_id=$2 AND NOT w.is_default AND w.name='数据分析演示'
 AND EXISTS (SELECT 1 FROM issue_status s WHERE s.workspace_id=w.workspace_id AND s.name='分析交付' AND s.category='started' AND w.steps @> jsonb_build_array(jsonb_build_object('status_key',s.key)))`
	if dbfx.Count(t, query, ws, id) != 1 {
		t.Fatal("missing official workflow or custom status")
	}
	if r := checkResourceFixture(t, ws, id, 1, true, resourcetest.Analysis, 200); r["state"] != "unchanged" {
		t.Fatal(r)
	}
	if r := checkResourceFixture(t, ws, id, 1, true, resourcetest.AddedStep, 200); r["state"] != "applied" {
		t.Fatal(r)
	}
	if dbfx.Count(t, query, ws, id) != 1 || dbfx.Count(t, "SELECT count(*) FROM issue_workflow WHERE workspace_id=$1 AND NOT is_default", ws) != 1 {
		t.Fatal("duplicate workflow")
	}
	if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue q JOIN agent a ON a.id=q.agent_id WHERE a.workspace_id=$1", ws) != 0 {
		t.Fatal("installation started a task")
	}
}

func TestResourceReleasePair(t *testing.T) {
	a, b := os.Getenv("MULTICA_TEST_RESOURCE_BASE"), os.Getenv("MULTICA_TEST_RESOURCE_RELEASE")
	if a == "" || b == "" {
		t.Skip("provide two releases")
	}
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	fx := testutil.New(testPool, ws, testUserID)
	var checkInFlight func()
	for i, dir := range []string{a, b, a} {
		op := resourceInstallPost(t, ws, "prepare", source, 200)
		release := readExternalRelease(t, dir)
		body := resourceInstallCandidate(op["operation_id"], release)
		if i == 1 {
			body["git_commit"] = strings.Repeat("b", 40)
		}
		result := resourceInstallPost(t, ws, "evaluate", body, 200)
		if result["state"] != "applied" {
			t.Fatal(result)
		}
		source = map[string]any{"subscription_id": result["subscription_id"], "revision": i + 1, "automatic": true}
		if checkInFlight != nil {
			checkInFlight()
		}
		var roles []service.ResourceAgent
		if err := json.Unmarshal(release.Files["agents.json"], &roles); err != nil {
			t.Fatal(err)
		}
		tested := map[int32]bool{}
		var sample service.ResourceAgent
		for _, role := range roles {
			var live int32
			var instructions string
			dbfx.QueryRow(t, `SELECT a.max_concurrent_tasks,a.instructions FROM agent a JOIN resource_binding b ON b.object_id=a.id WHERE b.workspace_id=$1 AND b.kind='agent' AND b.package_key=$2`, ws, role.Key).Scan(&live, &instructions)
			if instructions != role.Instructions || role.MaxConcurrentTasks != 0 && live != role.MaxConcurrentTasks {
				t.Fatalf("installed role %s: limit %d", role.Key, live)
			}
			if role.MaxConcurrentTasks == 0 {
				continue
			}
			if sample.Key == "" {
				sample = role
			}
			if !tested[live] && (live == 1 || live == 3 || live == 5) {
				tested[live] = true
				exerciseResourceCapacity(t, ws, rt, role.Key, int(live))
			}
		}
		checkInFlight = nil
		if sample.Key != "" {
			queueResourceProjects(t, ws, rt, sample.Key, 1)
			running := claimResourceBatch(t, rt, 1)[0]
			checkInFlight = func() {
				resources, err := testHandler.TaskService.TaskResources(t.Context(), parseUUID(ws), running)
				if err != nil || resources.Agent == nil || resources.Agent.Instructions != sample.Instructions {
					t.Fatalf("lost pinned instructions for %s: %v", sample.Key, err)
				}
				finishResourceTask(t, running)
			}
			if i == 2 {
				checkInFlight()
			}
		}
		for _, name := range []string{"frontend-delivery", "general-delivery"} {
			var flow string
			dbfx.QueryRow(t, "SELECT object_id::text FROM resource_binding WHERE workspace_id=$1 AND kind='workflow' AND package_key LIKE '%'||$2||'%'", ws, name).Scan(&flow)
			project := fx.Project(t, name, testutil.Cols{"workflow_id": flow})
			req := newRequest("POST", "/api/issues?workspace_id="+ws, map[string]any{"title": project, "project_id": project})
			req.Header.Set("X-Workspace-ID", ws)
			var issue struct{ ID string }
			testutil.Call(t, testHandler.CreateIssue, req).Want(201).JSON(&issue)
			_, _, agent := issueStatusAndAssignee(t, issue.ID)
			task, err := testHandler.TaskService.ClaimTask(t.Context(), parseUUID(agent))
			if err != nil || task == nil {
				t.Fatal(err)
			}
			dbfx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1 AND issue_id=$2", task.ID, issue.ID)
			resources, err := testHandler.TaskService.TaskResources(t.Context(), parseUUID(ws), *task)
			if err != nil || resources.Agent == nil {
				t.Fatalf("missing initial role: %v", err)
			}
			if dbfx.Count(t, "SELECT count(*) FROM agent WHERE id=$1 AND instructions=$2", agent, resources.Agent.Instructions) != 1 {
				t.Fatal("wrong first task instructions")
			}
			questionBody := exportQuestionBody("")
			delete(questionBody, "parent_id")
			q := agentRequest("POST", "/api/issues/"+issue.ID+"/comments", questionBody, agent, task.ID.String())
			q.Header.Set("X-Workspace-ID", ws)
			var question CommentResponse
			testutil.Call(t, testHandler.CreateComment, withURLParam(q, "id", issue.ID)).Want(201).JSON(&question)
			reply := newRequest("POST", "/api/comments/"+question.ID+"/question-answer", map[string]any{"answers": []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}})
			reply.Header.Set("X-Workspace-ID", ws)
			testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(reply, "commentId", question.ID)).Want(201)
			if _, err := testHandler.TaskService.CompleteTask(t.Context(), task.ID, []byte("{}"), "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			finish := func(agent string) {
				next, err := testHandler.TaskService.ClaimTask(t.Context(), parseUUID(agent))
				if err != nil || next == nil || next.IssueID.String() != issue.ID {
					t.Fatalf("claim %s: %v", agent, err)
				}
				dbfx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", next.ID)
				if _, err := testHandler.TaskService.CompleteTask(t.Context(), next.ID, []byte("{}"), "", "", "", false, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			finish(agent)
			row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issue.ID))
			if err != nil {
				t.Fatal(err)
			}
			pinned, err := service.PinnedIssueWorkflow(t.Context(), testHandler.Queries, row)
			var expected struct {
				Steps []struct {
					StatusKey string `json:"status_key"`
					Handler   struct{ Name string }
				}
			}
			if err != nil || pinned == nil || json.Unmarshal(release.Files["workflows/"+name+".json"], &expected) != nil || len(pinned.Steps) != len(expected.Steps) {
				t.Fatalf("wrong release steps: %v", err)
			}
			if dbfx.Count(t, "SELECT count(*) FROM agent WHERE id=$1 AND name=$2", agent, expected.Steps[0].Handler.Name) != 1 {
				t.Fatal("wrong first handler")
			}
			var route []string
			for key := "todo"; key != "in_progress"; {
				step, ok := pinned.Step(key)
				if !ok || step.NextStatusKey == "" || len(route) >= len(pinned.Steps) {
					t.Fatal("missing or cyclic forward route")
				}
				key = step.NextStatusKey
				route = append(route, key)
			}
			route = append(route, "in_review", "in_progress", "in_review")
			for index, step := range expected.Steps {
				if step.StatusKey == "acceptance" {
					route = append(route, pinned.Steps[index].StatusKey)
				}
			}
			var reviewer string
			for _, status := range append(route, "done") {
				req := withURLParam(newRequest("PUT", "/api/issues/"+issue.ID, map[string]any{"status": status}), "id", issue.ID)
				req.Header.Set("X-Workspace-ID", ws)
				testutil.Call(t, testHandler.UpdateIssue, req).Want(200)
				got, kind, id := issueStatusAndAssignee(t, issue.ID)
				if got != status || status != "done" && kind != "agent" {
					t.Fatal(got, kind)
				}
				if status != "done" {
					finish(id)
				}
				if status == "in_review" {
					if reviewer != "" && reviewer != id {
						t.Fatal("reviewer changed")
					}
					reviewer = id
				}
			}
		}
	}
}

func applyLimitRelease(t *testing.T, ws string, source map[string]any, limits map[string]any, commit string) map[string]any {
	t.Helper()
	op := resourceInstallPost(t, ws, "prepare", source, 200)
	body := resourceInstallCandidate(op["operation_id"], resourcetest.WithLimits(limits))
	body["git_commit"] = strings.Repeat(commit, 40)
	return resourceInstallPost(t, ws, "evaluate", body, 200)
}

func TestResourceLimitUpdates(t *testing.T) {
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	recorder := &terminalWakeupRecorder{}
	previous := testHandler.TaskService.Wakeup
	testHandler.TaskService.Wakeup = recorder
	t.Cleanup(func() { testHandler.TaskService.Wakeup = previous })
	apply := func(commit string, limits map[string]any, wakes int) map[string]any {
		t.Helper()
		recorder.calls = nil
		result := applyLimitRelease(t, ws, source, limits, commit)
		if len(recorder.calls) != wakes || wakes == 1 && recorder.calls[0].runtimeID != rt {
			t.Fatalf("wakes %v, result %v", recorder.calls, result)
		}
		if result["state"] == "applied" {
			source = map[string]any{"subscription_id": result["subscription_id"], "revision": result["revision"], "automatic": true}
		}
		return result
	}
	check := func(key string, live, base int) {
		t.Helper()
		if dbfx.Count(t, `SELECT count(*) FROM resource_binding b JOIN agent a ON a.id=b.object_id
			WHERE b.workspace_id=$1 AND b.kind='agent' AND b.package_key=$2 AND a.max_concurrent_tasks=$3
			AND COALESCE((b.upstream->'value'->>'max_concurrent_tasks')::int,1)=$4`, ws, key, live, base) != 1 {
			t.Fatalf("%s expected live %d baseline %d", key, live, base)
		}
	}
	warn := func(r map[string]any, key string) {
		reason, _ := r["reason"].(string)
		if r["state"] != "applied" || !strings.Contains(reason, key) || !strings.Contains(reason, "max_concurrent_tasks") || !strings.Contains(reason, "1–50") {
			t.Fatal(r)
		}
	}
	warn(apply("a", map[string]any{"analyst": 5, "review": false}, 0), "review")
	check("analyst", 5, 5)
	check("review", 1, 1)
	check("deliver", 1, 1)
	warn(apply("b", map[string]any{"analyst": nil, "review": 3, "deliver": 50}, 1), "analyst")
	check("analyst", 5, 5)
	check("review", 3, 3)
	check("deliver", 50, 50)
	apply("c", map[string]any{"analyst": 3}, 1)
	check("analyst", 3, 3)
	apply("a", map[string]any{"analyst": 5, "review": false}, 1)
	check("analyst", 5, 5)
	edit := func(n int) {
		dbfx.Exec(t, `UPDATE agent SET max_concurrent_tasks=$2 WHERE workspace_id=$1 AND name='分析员'`, ws, n)
	}
	edit(4)
	apply("d", nil, 0)
	check("analyst", 4, 5)
	preview := func() map[string]any {
		t.Helper()
		r := apply("c", map[string]any{"analyst": 3}, 0)
		raw, _ := json.Marshal(r["changes"])
		if r["state"] != "pending" || !strings.Contains(string(raw), "analyst/max_concurrent_tasks · 4 → 3") {
			t.Fatal(r)
		}
		return r
	}
	r := preview()
	edit(2)
	r["decision"] = "apply"
	resourceInstallPost(t, ws, "evaluate", r, 409)
	check("analyst", 2, 5)
	edit(4)
	r["decision"] = "keep"
	kept := resourceInstallPost(t, ws, "evaluate", r, 200)
	if len(recorder.calls) != 0 {
		t.Fatal(recorder.calls)
	}
	check("analyst", 4, 5)
	source["revision"] = kept["revision"]
	source["automatic"] = false
	r = preview()
	r["decision"] = "apply"
	resourceInstallPost(t, ws, "evaluate", r, 200)
	check("analyst", 3, 3)
	if len(recorder.calls) != 1 {
		t.Fatal(recorder.calls)
	}

	recorder.calls = nil
	source["revision"] = kept["revision"].(float64) + 1
	source["automatic"] = false
	pending := apply("e", map[string]any{"analyst": 2}, 0)
	pending["decision"] = "apply"
	failResourceCommit(t, ws)
	resourceInstallPost(t, ws, "evaluate", pending, 500)
	check("analyst", 3, 3)
	if len(recorder.calls) != 0 {
		t.Fatal("rolled back update notified runtime")
	}
}
