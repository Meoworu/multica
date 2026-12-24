package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service/resourcetest"
	"github.com/multica-ai/multica/server/internal/testutil"
)

const resourceTestRoute = "/api/local/resource-subscriptions"

func resourceInstallWorkspace(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	ws := dbfx.Workspace(t, "Resource install", "install-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	fx := testutil.New(testPool, ws, testUserID)
	runtimeID := fx.Runtime(t, "Fixture runtime", testutil.Cols{"provider": "codex", "runtime_mode": "local"})
	t.Cleanup(func() {
		ctx := context.WithoutCancel(t.Context())
		id := parseUUID(ws)
		q := testHandler.Queries
		for _, err := range []error{q.DeleteWorkspaceLeafData(ctx, id), q.DeleteWorkspaceSquadsAndSkills(ctx, id), q.DeleteWorkspaceAgents(ctx, id)} {
			if err != nil {
				t.Errorf("workspace cleanup: %v", err)
			}
		}
	})
	return ws, runtimeID
}

func resourceInstallPost(t *testing.T, ws, action string, body map[string]any, status int) map[string]any {
	t.Helper()
	req := newRequest(http.MethodPost, resourceTestRoute+"/"+action, body)
	req.Header.Set("X-Workspace-ID", ws)
	w := httptest.NewRecorder()
	switch action {
	case "prepare":
		testHandler.PrepareResourceSubscription(w, req)
	case "evaluate":
		testHandler.EvaluateResourceSubscription(w, req)
	default:
		t.Fatal("unknown action")
	}
	if w.Code != status {
		t.Fatalf("%s: got %d, want %d: %s", action, w.Code, status, w.Body)
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return result
}

func resourceInstallSource() map[string]any {
	return map[string]any{"repository": "https://example.invalid/team/package.git", "branch": "main", "directory": "multica", "auto_update": true, "trusted": true}
}

func resourceInstallCandidate(operation any, release resourcetest.Release) map[string]any {
	files := make([]map[string]any, 0, len(release.Files))
	for path, content := range release.Files {
		files = append(files, map[string]any{"path": path, "mode": "100644", "content": content})
	}
	return map[string]any{"operation_id": operation, "git_commit": strings.Repeat("a", 40), "manifest": release.Manifest, "files": files}
}

func TestResourceInstallResumeAndRepeat(t *testing.T) {
	ws, runtimeID := resourceInstallWorkspace(t)
	dbfx.Runtime(t, "Another runtime", testutil.Cols{"workspace_id": ws, "provider": "codex", "runtime_mode": "local"})
	source := resourceInstallSource()
	start := resourceInstallPost(t, ws, "prepare", source, 200)
	if start["state"] != "prepared" || start["operation_id"] == nil {
		t.Fatalf("prepare: %v", start)
	}
	release := resourcetest.Build(resourcetest.Multi)
	candidate := resourceInstallCandidate(start["operation_id"], release)
	choice := resourceInstallPost(t, ws, "evaluate", candidate, 200)
	if choice["state"] != "runtime" || choice["candidate_id"] == nil || choice["manifest_sha256"] != fmt.Sprintf("%x", sha256.Sum256(release.Manifest)) || choice["git_commit"] != candidate["git_commit"] {
		t.Fatalf("missing candidate identity: %v", choice)
	}
	assertResourceWorkspaceEmpty(t, ws)
	resume := map[string]any{"operation_id": start["operation_id"], "candidate_id": choice["candidate_id"], "git_commit": choice["git_commit"], "manifest_sha256": choice["manifest_sha256"], "runtime_id": runtimeID}
	applied := resourceInstallPost(t, ws, "evaluate", resume, 200)
	if applied["state"] != "applied" || applied["subscription_id"] == nil {
		t.Fatalf("resume: %v", applied)
	}
	again := resourceInstallPost(t, ws, "evaluate", resume, 200)
	if again["state"] != "applied" || again["subscription_id"] != applied["subscription_id"] {
		t.Fatalf("replayed resume: %v", again)
	}
	for range 2 {
		dup := resourceInstallPost(t, ws, "prepare", source, 200)
		if dup["state"] != "duplicate" || dup["subscription_id"] != applied["subscription_id"] {
			t.Fatalf("duplicate: %v", dup)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM resource_binding WHERE workspace_id=$1 AND subscription_id=$2 AND NOT withdrawn`, ws, applied["subscription_id"]); n != 4 {
		t.Fatalf("bindings: got %d, want 4", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM resource_install WHERE workspace_id=$1`, ws); n != 1 {
		t.Fatalf("install history: got %d, want 1", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent a
 JOIN agent_skill b ON b.agent_id=a.id JOIN skill k ON k.id=b.skill_id AND k.workspace_id=a.workspace_id
 JOIN squad s ON s.workspace_id=a.workspace_id AND s.leader_id=a.id
 JOIN squad_member m ON m.squad_id=s.id AND m.member_id=a.id AND m.member_type='agent'
 JOIN issue_workflow w ON w.workspace_id=a.workspace_id
 WHERE a.workspace_id=$1 AND a.runtime_id=$2 AND a.name='Reader' AND k.name='sample'
 AND s.name='Team' AND s.handoff_mode='leader' AND m.role='Reader'
 AND w.name='Sample' AND w.steps @> jsonb_build_array(jsonb_build_object('status_key','todo','handler',jsonb_build_object('type','agent','id',a.id::text)))`, ws, runtimeID); n != 1 {
		t.Fatalf("expected one complete set of bound resources, got %d", n)
	}
	other, _ := resourceInstallWorkspace(t)
	req := newRequest("GET", resourceTestRoute, nil)
	req.Header.Set("X-Workspace-ID", other)
	w := httptest.NewRecorder()
	testHandler.ListResourceSubscriptions(w, req)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("other workspace: %d %s", w.Code, w.Body)
	}
}

func assertResourceWorkspaceEmpty(t *testing.T, ws string) {
	t.Helper()
	for _, table := range []string{"resource_subscription", "resource_install", "resource_binding", "resource_workflow", "resource_blob", "resource_snapshot", "agent", "squad", "skill"} {
		if n := dbfx.Count(t, "SELECT count(*) FROM "+table+" WHERE workspace_id=$1", ws); n != 0 {
			t.Errorf("%s: %d rows before commit", table, n)
		}
	}
}

func TestResourceInstallExpiredOrRevoked(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		status    int
	}{
		{"expired", "UPDATE resource_check SET expires_at=now()-interval '1 minute' WHERE workspace_id=$1", 409},
		{"revoked", "UPDATE member SET role='member' WHERE workspace_id=$1", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, runtimeID := resourceInstallWorkspace(t)
			source := resourceInstallSource()
			source["runtime_id"] = runtimeID
			start := resourceInstallPost(t, ws, "prepare", source, 200)
			dbfx.Exec(t, tc.sql, ws)
			resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(start["operation_id"], resourcetest.Build(resourcetest.Multi)), tc.status)
			assertResourceWorkspaceEmpty(t, ws)
		})
	}
}

func TestResourceInstallRollback(t *testing.T) {
	ws, runtimeID := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = runtimeID
	start := resourceInstallPost(t, ws, "prepare", source, 200)
	failResourceCommit(t, ws)
	resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(start["operation_id"], resourcetest.Build(resourcetest.Multi)), 500)
	assertResourceWorkspaceEmpty(t, ws)
}

func TestResourceExternalReleaseInstall(t *testing.T) {
	dir := os.Getenv("MULTICA_TEST_RESOURCE_RELEASE")
	if dir == "" {
		t.Skip("no acceptance release provided")
	}
	fixture := readExternalRelease(t, dir)
	raw := fixture.Manifest
	var manifest struct{ Files map[string]string }
	err := json.Unmarshal(raw, &manifest)
	if err != nil {
		t.Fatal(err)
	}
	ws, rt := resourceInstallWorkspace(t)
	src := resourceInstallSource()
	src["runtime_id"] = rt
	prepared := resourceInstallPost(t, ws, "prepare", src, 200)
	// Install a previous revision in memory, then update to the exact release.
	const script = "squads.json"
	prior := resourcetest.Release{Files: make(map[string][]byte)}
	for k, b := range fixture.Files {
		prior.Files[k] = b
	}
	var squads []map[string]any
	if err = json.Unmarshal(prior.Files[script], &squads); err != nil || len(squads) != 2 {
		t.Fatal(err)
	}
	squads[0]["instructions"] = "previous squad instructions"
	prior.Files[script], err = json.Marshal(squads)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Files[script] = fmt.Sprintf("%x", sha256.Sum256(prior.Files[script]))
	var previous map[string]any
	if err = json.Unmarshal(raw, &previous); err != nil {
		t.Fatal(err)
	}
	previous["files"] = manifest.Files
	prior.Manifest, err = json.Marshal(previous)
	if err != nil {
		t.Fatal(err)
	}
	first := resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(prepared["operation_id"], prior), 200)
	if first["state"] != "applied" {
		t.Fatal(first)
	}
	update := resourceInstallPost(t, ws, "prepare", map[string]any{"subscription_id": first["subscription_id"], "revision": 1, "automatic": true}, 200)
	body := resourceInstallCandidate(update["operation_id"], fixture)
	body["git_commit"] = strings.Repeat("b", 40)
	installed := resourceInstallPost(t, ws, "evaluate", body, 200)
	if installed["state"] != "applied" {
		t.Fatal(installed)
	}
	for kind, count := range map[string]int{"agent": 14, "skill": 29, "squad": 2, "workflow": 2} {
		if dbfx.Count(t, `SELECT count(*) FROM resource_binding WHERE workspace_id=$1 AND kind=$2`, ws, kind) != count {
			t.Fatal(kind)
		}
	}
	if dbfx.Count(t, `SELECT count(*) FROM agent_skill a JOIN skill s ON a.skill_id=s.id WHERE s.workspace_id=$1`, ws) != 44 {
		t.Fatal("skill bindings")
	}
	if dbfx.Count(t, `SELECT count(*) FROM squad s JOIN resource_binding leader ON leader.workspace_id=s.workspace_id AND leader.kind='agent' AND leader.object_id=s.leader_id
 JOIN squad_member m ON m.squad_id=s.id AND m.member_type='agent'
 JOIN resource_binding b ON b.workspace_id=s.workspace_id AND b.kind='agent' AND b.object_id=m.member_id
 JOIN jsonb_array_elements(($2::jsonb)->0->'members') member ON member->>'agent_key'=b.package_key AND member->>'role'=m.role
 WHERE s.workspace_id=$1 AND leader.package_key='coordinator' AND s.handoff_mode='direct' AND s.instructions=($2::jsonb)->0->>'instructions'`, ws, fixture.Files["squads.json"]) != 9 {
		t.Fatal("squad roster")
	}
	if dbfx.Count(t, `SELECT count(*) FROM resource_workflow WHERE workspace_id=$1`, ws) != 0 {
		t.Fatal("workflow role bindings")
	}
	if dbfx.Count(t, `SELECT count(*) FROM jsonb_array_elements($2::jsonb) def
 CROSS JOIN LATERAL jsonb_array_elements_text(def->'skills') assigned
 JOIN resource_binding b ON b.workspace_id=$1 AND b.kind='agent' AND b.package_key=def->>'key'
 JOIN agent a ON a.id=b.object_id AND a.workspace_id=b.workspace_id AND a.instructions=def->>'instructions'
 JOIN agent_skill link ON link.agent_id=a.id AND link.enabled
 JOIN skill s ON s.id=link.skill_id AND s.workspace_id=b.workspace_id AND s.name=assigned.value`, ws, fixture.Files["agents.json"]) != 44 {
		t.Fatal("agent assignments")
	}

}

func failResourceCommit(t *testing.T, ws string) {
	// Fail at commit so the test exercises rollback regardless of insert order.
	name := "fail_resource_" + strings.ReplaceAll(ws, "-", "")
	dbfx.Exec(t, fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'fixture-only installation failure'; END; $$`, name))
	dbfx.Cleanup(t, "DROP FUNCTION IF EXISTS "+name+"()")
	ddl := fmt.Sprintf(`CREATE CONSTRAINT TRIGGER %s AFTER INSERT ON resource_install
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.workspace_id='%s'::uuid)
 EXECUTE FUNCTION %s()`, name, ws, name)
	if err := testutil.ExecDDL(t.Context(), testPool, ddl); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := testutil.ExecDDL(context.WithoutCancel(t.Context()), testPool, "DROP TRIGGER IF EXISTS "+name+" ON resource_install"); err != nil {
			t.Error(err)
		}
	})
}

func readExternalRelease(t *testing.T, dir string) resourcetest.Release {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Files map[string]string `json:"files"`
	}
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	fixture := resourcetest.Release{Manifest: raw, Files: map[string][]byte{}}
	for path := range manifest.Files {
		if !filepath.IsLocal(path) {
			t.Fatal("unsafe fixture path")
		}
		b, e := os.ReadFile(filepath.Join(dir, path))
		if e != nil {
			t.Fatal(e)
		}
		fixture.Files[path] = b
	}
	return fixture
}
