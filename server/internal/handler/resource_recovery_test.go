package handler

import (
	"context"
	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service/resourcetest"
	"net/http/httptest"
	"testing"
)

func TestResourceConflictRecovery(t *testing.T) {
	ws, id := installResourceFixture(t)
	edit := func(body string) {
		dbfx.Exec(t, `UPDATE skill_file SET content=$2 WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id=$1) AND path='scripts/run.js'`, ws, body)
	}
	edit("local")
	pending := checkResourceFixture(t, ws, id, 2, true, resourcetest.ScriptUpdate, 200)
	if pending["state"] != "pending" {
		t.Fatal(pending)
	}
	pending["decision"] = "apply"
	edit("later")
	req := newRequest("POST", resourceTestRoute+"/"+id+"/decision", pending)
	req.Header.Set("X-Workspace-ID", ws)
	w := httptest.NewRecorder()
	testHandler.EvaluateResourceSubscription(w, req)
	if w.Code != 409 {
		t.Fatalf("expected stale confirmation, got %d", w.Code)
	}
	if dbfx.Count(t, `SELECT count(*) FROM skill_file f JOIN skill s ON s.id=f.skill_id WHERE s.workspace_id=$1 AND f.content='later'`, ws) != 1 {
		t.Fatal("overwritten edit")
	}
}
func TestResourceUpdatePreservesLocal(t *testing.T) {
	ws, id := installResourceFixture(t)
	dbfx.Exec(t, `UPDATE agent SET instructions='keep',model='my-model' WHERE workspace_id=$1`, ws)
	dbfx.Exec(t, `UPDATE skill_file SET content='local' WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id=$1) AND path='templates/input.md'`, ws)
	if v := checkResourceFixture(t, ws, id, 3, true, resourcetest.ScriptUpdate, 200); v["state"] != "applied" {
		t.Fatal(v)
	}
	if dbfx.Count(t, `SELECT count(*) FROM agent WHERE workspace_id=$1 AND instructions='keep' AND model='my-model'`, ws) != 1 {
		t.Fatal("lost agent settings")
	}
	if dbfx.Count(t, `SELECT count(*) FROM skill_file f JOIN skill s ON s.id=f.skill_id WHERE s.workspace_id=$1 AND f.content='local'`, ws) != 1 {
		t.Fatal("lost template edit")
	}
}

func TestResourceRemoveRestore(t *testing.T) {
	ws, id := installResourceFixture(t)
	start := resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": 1, "automatic": true}, 200)
	removeResourceFixture(t, ws, id)
	resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(start["operation_id"], resourcetest.Build(resourcetest.ScriptUpdate)), 409)
	verifyResourceRestore(t, ws, id)
}
func removeResourceFixture(t *testing.T, ws, id string) {
	r := newRequest("DELETE", resourceTestRoute+"/"+id, map[string]any{"revision": 1})
	r.Header.Set("X-Workspace-ID", ws)
	route := chi.NewRouteContext()
	route.URLParams.Add("id", id)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, route))
	w := httptest.NewRecorder()
	testHandler.ChangeResourceSubscription(w, r)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": id, "revision": 1, "automatic": true}, 409)
}
func verifyResourceRestore(t *testing.T, ws, id string) {
	if dbfx.Count(t, `SELECT count(*) FROM resource_binding WHERE workspace_id=$1`, ws) != 4 {
		t.Fatal("removed bindings")
	}
	op := resourceInstallPost(t, ws, "prepare", resourceInstallSource(), 200)
	v := resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(op["operation_id"], resourcetest.Build(resourcetest.Multi)), 200)
	if v["subscription_id"] != id || v["state"] != "applied" {
		t.Fatal(v)
	}
	if dbfx.Count(t, `SELECT count(*) FROM skill WHERE workspace_id=$1`, ws) != 1 {
		t.Fatal("duplicate skill")
	}
}

func TestResourceUpdateRollbackIsolation(t *testing.T) {
	ws, id := installResourceFixture(t)
	other, otherID := installResourceFixture(t)
	failResourceCommit(t, ws)
	checkResourceFixture(t, ws, id, 1, true, resourcetest.ScriptUpdate, 500)
	if dbfx.Count(t, `SELECT count(*) FROM resource_install WHERE workspace_id=$1`, ws) != 1 ||
		dbfx.Count(t, `SELECT count(*) FROM skill_file f JOIN skill s ON s.id=f.skill_id WHERE s.workspace_id=$1 AND f.content LIKE '%// B%'`, ws) != 0 {
		t.Fatal("failed commit changed the installation")
	}
	if v := checkResourceFixture(t, other, otherID, 1, true, resourcetest.ScriptUpdate, 200); v["state"] != "applied" {
		t.Fatal(v)
	}
}

func TestResourceRejectedRestore(t *testing.T) {
	ws, id := installResourceFixture(t)
	removeResourceFixture(t, ws, id)
	dbfx.Exec(t, "UPDATE resource_binding SET withdrawn=true WHERE workspace_id=$1 AND kind='skill'", ws)
	op := resourceInstallPost(t, ws, "prepare", resourceInstallSource(), 200)
	resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(op["operation_id"], resourcetest.Build(resourcetest.Multi)), 409)
	if dbfx.Count(t, "SELECT count(*) FROM resource_subscription WHERE workspace_id=$1 AND removed_at IS NOT NULL", ws) != 1 {
		t.Fatal("restored ambiguous owner")
	}
}

func TestResourceLocalLinks(t *testing.T) {
	ws, id := installResourceFixture(t)
	dbfx.Exec(t, "UPDATE agent_skill SET enabled=false WHERE agent_id IN (SELECT id FROM agent WHERE workspace_id=$1)", ws)
	dbfx.Exec(t, "UPDATE squad_member SET role='Editor' WHERE squad_id IN (SELECT id FROM squad WHERE workspace_id=$1)", ws)
	if v := checkResourceFixture(t, ws, id, 3, true, resourcetest.ScriptUpdate, 200); v["state"] != "applied" {
		t.Fatal(v)
	}
	if dbfx.Count(t, `SELECT count(*) FROM resource_snapshot r JOIN resource_install i ON i.snapshot_id=r.id JOIN resource_subscription s ON s.current_install_id=i.id, jsonb_array_elements(r.resources->'bindings') o WHERE s.workspace_id=$1 AND ((o->>'kind'='agent' AND NOT o?'bindings') OR (o->>'kind'='squad' AND o->'value'->'Members'->0->>'Role'='Editor'))`, ws) != 2 {
		t.Fatal("local role or disabled link lost")
	}
}
func TestResourceStaleCandidate(t *testing.T) {
	ws, id := installResourceFixture(t)
	old := checkResourceFixture(t, ws, id, 1, false, resourcetest.ScriptUpdate, 200)
	old["decision"] = "apply"
	current := checkResourceFixture(t, ws, id, 1, false, resourcetest.ConflictingUpdate, 200)
	if current["state"] != "pending" {
		t.Fatal(current)
	}
	resourceInstallPost(t, ws, "evaluate", old, 409)
}

func TestResourceWorkflowPreservesLocalEdits(t *testing.T) {
	ws, sub := installResourceFixture(t)
	dbfx.Exec(t, "UPDATE issue_workflow SET name='Local sample',description='keep' WHERE workspace_id=$1 AND NOT is_default", ws)
	var rev int
	dbfx.QueryRow(t, "SELECT revision FROM resource_subscription WHERE workspace_id=$1 AND id=$2", ws, sub).Scan(&rev)
	if result := checkResourceFixture(t, ws, sub, rev, true, resourcetest.ScriptUpdate, 200); result["state"] != "applied" {
		t.Fatal(result)
	}
	if dbfx.Count(t, "SELECT count(*) FROM issue_workflow WHERE workspace_id=$1 AND name='Local sample' AND description='keep'", ws) != 1 {
		t.Fatal("lost local workflow edits")
	}
}

func TestResourceWorkflowOwnership(t *testing.T) {
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	start := resourceInstallPost(t, ws, "prepare", source, 200)
	result := resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(start["operation_id"], resourcetest.Build(resourcetest.Analysis)), 200)
	sub := result["subscription_id"].(string)
	var owner string
	dbfx.QueryRow(t, "SELECT id FROM agent WHERE workspace_id=$1 AND name='分析员'", ws).Scan(&owner)
	if r := checkResourceFixture(t, ws, sub, 1, true, resourcetest.RenamedRole, 200); r["state"] != "applied" {
		t.Fatal(r)
	}
	if dbfx.Count(t, "SELECT count(*) FROM agent WHERE workspace_id=$1 AND id=$2 AND name='研究员'", ws, owner) != 1 {
		t.Fatal("agent identity changed")
	}
	source["repository"] = "https://example.invalid/other/package.git"
	other := resourceInstallPost(t, ws, "prepare", source, 200)
	resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(other["operation_id"], resourcetest.Build(resourcetest.Alternate)), 409)
	checkResourceFixture(t, ws, sub, 2, true, resourcetest.ConflictingCategory, 409)
	if dbfx.Count(t, "SELECT count(*) FROM resource_subscription WHERE workspace_id=$1", ws) != 1 || dbfx.Count(t, "SELECT count(*) FROM agent WHERE workspace_id=$1 AND id=$2 AND name='研究员'", ws, owner) != 1 {
		t.Fatal("conflict did not roll back")
	}
}
