package handler

import (
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service/resourcetest"
	"github.com/multica-ai/multica/server/internal/testutil"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResourceDescription(t *testing.T) {
	ws, id := installResourceFixture(t)
	dbfx.Exec(t, "UPDATE skill SET description='local' WHERE workspace_id=$1", ws)
	if v := checkResourceFixture(t, ws, id, 2, true, resourcetest.ScriptUpdate, 200); v["state"] != "applied" {
		t.Fatal(v)
	}
	if dbfx.Count(t, "SELECT count(*) FROM skill WHERE workspace_id=$1 AND description='local'", ws) != 1 {
		t.Fatal("description lost")
	}
	v := checkResourceFixture(t, ws, id, 3, true, resourcetest.DescriptionUpdate, 200)
	if v["state"] != "pending" {
		t.Fatal(v)
	}
	v["decision"] = "apply"
	dbfx.Exec(t, "UPDATE skill SET description='later' WHERE workspace_id=$1", ws)
	resourceInstallPost(t, ws, "evaluate", v, 409)
}

func TestResourceReintroduce(t *testing.T) {
	for _, variant := range []resourcetest.Variant{resourcetest.SkillOnly, resourcetest.RolesOnly} {
		ws, id := installResourceFixture(t)
		for i, v := range []resourcetest.Variant{variant, resourcetest.Multi} {
			pending := checkResourceFixture(t, ws, id, i+1, true, v, 200)
			if pending["state"] == "runtime" {
				pending["runtime_id"] = pending["runtimes"].([]any)[0].(map[string]any)["id"]
				pending = resourceInstallPost(t, ws, "evaluate", pending, 200)
			}
			if pending["state"] != "pending" {
				t.Fatal(pending)
			}
			pending["decision"] = "apply"
			if got := resourceInstallPost(t, ws, "evaluate", pending, 200); got["state"] != "applied" {
				t.Fatal(got)
			}
		}
		if dbfx.Count(t, "SELECT count(*) FROM resource_binding WHERE workspace_id=$1 AND NOT withdrawn", ws) != 4 {
			t.Fatal("missing bindings")
		}
	}
}

func TestResourceWorkflowDetails(t *testing.T) {
	ws, id := installResourceFixture(t)
	checkResourceFixture(t, ws, id, 1, true, resourcetest.BadDigest, 422)
	var agent string
	if err := testPool.QueryRow(t.Context(), "UPDATE agent SET name='Local Reader' WHERE workspace_id=$1 RETURNING id", ws).Scan(&agent); err != nil {
		t.Fatal(err)
	}
	r := withURLParams(newRequest("GET", resourceTestRoute+"/"+id, nil), "id", id)
	r.Header.Set("X-Workspace-ID", ws)
	w := httptest.NewRecorder()
	testHandler.ListResourceSubscriptions(w, r)
	for _, want := range []string{"digest_mismatch", "Local Reader", agent, "workflow_roles", `"role":"Reader"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing %s: %s", want, w.Body)
		}
	}
}

func TestResourceInvalidClaim(t *testing.T) {
	for _, batch := range []bool{false, true} {
		ctx := t.Context()
		ws, _ := installResourceFixture(t)
		fx := testutil.New(testPool, ws, testUserID)
		var agent, rt string
		if err := testPool.QueryRow(ctx, "SELECT id,runtime_id FROM agent WHERE workspace_id=$1", ws).Scan(&agent, &rt); err != nil {
			t.Fatal(err)
		}
		dbfx.Exec(t, "UPDATE skill SET name='renamed' WHERE workspace_id=$1", ws)
		enqueue := func(a string, priority int) string {
			issue := fx.Issue(t, "test", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": a})
			return fx.Task(t, a, testutil.Cols{"runtime_id": rt, "issue_id": issue, "priority": priority, "originator_user_id": testUserID, "accountable_user_id": testUserID})
		}
		bad := enqueue(agent, 10)
		good := enqueue(fx.Agent(t, "Healthy", rt), 0)
		svc := testHandler.TaskService
		if batch {
			tasks, _, err := svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{parseUUID(rt)}, 2)
			if err != nil || len(tasks) != 1 || tasks[0].ID != parseUUID(good) {
				t.Fatalf("batch %d %v", len(tasks), err)
			}
		} else {
			task, err := svc.ClaimTaskForRuntime(ctx, parseUUID(rt))
			if err != nil || task == nil || task.ID != parseUUID(good) {
				t.Fatalf("single %v %v", task, err)
			}
		}
		if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='failed' AND failure_reason='resource_binding_invalid'", bad) != 1 || dbfx.Count(t, "SELECT count(*) FROM resource_cycle WHERE workspace_id=$1 AND issue_id=(SELECT issue_id FROM agent_task_queue WHERE id=$2)", ws, bad) != 0 {
			t.Fatal("invalid task not isolated")
		}
		dbfx.Exec(t, "UPDATE skill SET name='sample' WHERE workspace_id=$1", ws)
		retry := enqueue(agent, 10)
		if task, err := svc.ClaimTask(ctx, parseUUID(agent)); err != nil || task == nil || task.ID != parseUUID(retry) {
			t.Fatalf("repair %v %v", task, err)
		}
	}
}

func TestResourceBackgroundFailure(t *testing.T) {
	ws, id := installResourceFixture(t)
	for _, code := range []string{"git_failed", "source_changed", "untrusted diagnostics"} {
		op := resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": 1, "automatic": true}, 200)
		r := newRequest("POST", resourceTestRoute+"/result", map[string]any{"operation_id": op["operation_id"], "code": code})
		r.Header.Set("X-Workspace-ID", ws)
		w := httptest.NewRecorder()
		testHandler.ResourceResult(w, r)
		if code == "untrusted diagnostics" {
			code = "failed"
		}
		if w.Code != 200 || dbfx.Count(t, "SELECT count(*) FROM resource_subscription WHERE workspace_id=$1 AND id=$2 AND check_result=$3", ws, id, code) != 1 {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
	}
}

func TestResourceRestoreRejectsReplacement(t *testing.T) {
	ws, id := installResourceFixture(t)
	pending := checkResourceFixture(t, ws, id, 1, true, resourcetest.RolesOnly, 200)
	pending["decision"] = "apply"
	resourceInstallPost(t, ws, "evaluate", pending, 200)
	dbfx.Exec(t, "UPDATE skill SET name='renamed' WHERE workspace_id=$1", ws)
	dbfx.Exec(t, "INSERT INTO skill(workspace_id,name,description,content,created_by) VALUES($1,'sample','other','other',$2)", ws, testUserID)
	got := checkResourceFixture(t, ws, id, 2, true, resourcetest.Multi, 409)
	if got["path"] != "skill/sample" || got["code"] != "resource_binding_invalid" {
		t.Fatal(got)
	}
	if dbfx.Count(t, "SELECT count(*) FROM skill WHERE workspace_id=$1 AND name='sample' AND description='other'", ws) != 1 {
		t.Fatal("replacement modified")
	}
}

func TestResourceAgentUsesSecretCodec(t *testing.T) {
	enableAgentSecretsForTest(t, 7)
	ws, _ := installResourceFixture(t)
	var id string
	if err := testPool.QueryRow(t.Context(), "SELECT id FROM agent WHERE workspace_id=$1", ws).Scan(&id); err != nil {
		t.Fatal(err)
	}
	stored := readStoredAgentSecretColumns(t, id)
	if len(stored.mcpSealed) == 0 || len(stored.mcp) != 0 || string(stored.env) != "{}" || string(stored.args) != "[]" {
		t.Fatal("resource agent did not use the configured secret codec")
	}
}
