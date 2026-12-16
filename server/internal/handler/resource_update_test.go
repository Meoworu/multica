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
