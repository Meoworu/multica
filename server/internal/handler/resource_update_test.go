package handler

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/service/resourcetest"
	"net/http/httptest"
	"strings"
	"testing"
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
