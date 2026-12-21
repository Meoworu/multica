package handler

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service/resourcetest"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Use a fixture Git repository whose last two commits are the single-team
// release and its dual-team upgrade. Never execute scripts from the fixture.
func TestGeneralPackageUpgrade(t *testing.T) {
	repo := os.Getenv("MULTICA_TEST_GENERAL_REPO")
	if repo == "" {
		t.Skip("no Git release fixture provided")
	}
	git := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		data, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	head := strings.TrimSpace(string(git("rev-parse", "HEAD")))
	previous := strings.TrimSpace(string(git("rev-parse", head+"^")))
	ws, rt := resourceInstallWorkspace(t)
	apply := func(source map[string]any, commit string) string {
		t.Helper()
		release := resourcetest.Release{Files: make(map[string][]byte)}
		reader := tar.NewReader(bytes.NewReader(git("archive", "--format=tar", commit+":multica")))
		for {
			h, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.Typeflag == tar.TypeDir {
				continue
			}
			if h.Typeflag != tar.TypeReg {
				t.Fatalf("non-regular fixture file %s", h.Name)
			}
			data, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			if h.Name == "manifest.json" {
				release.Manifest = data
			} else {
				release.Files[h.Name] = data
			}
		}
		op := resourceInstallPost(t, ws, "prepare", source, 200)
		candidate := resourceInstallCandidate(op["operation_id"], release)
		candidate["git_commit"] = commit
		result := resourceInstallPost(t, ws, "evaluate", candidate, 200)
		if result["state"] != "applied" {
			t.Fatalf("install %s: %v", commit, result)
		}
		return result["subscription_id"].(string)
	}
	source := resourceInstallSource()
	source["runtime_id"] = rt
	id := apply(source, previous)
	const original = "SELECT object_id FROM resource_binding WHERE workspace_id=$1 AND subscription_id=$2 AND kind='agent' AND package_key='product'"
	var product string
	if err := testPool.QueryRow(t.Context(), original, ws, id).Scan(&product); err != nil {
		t.Fatal(err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM squad WHERE workspace_id=$1", ws) != 1 {
		t.Fatal("expected only original squad")
	}
	fx := testutil.New(testPool, ws, testUserID)
	claim := func(role, team string) *db.AgentTaskQueue {
		t.Helper()
		var agent, squad string
		if e := testPool.QueryRow(t.Context(), `SELECT a.object_id,s.object_id FROM resource_binding a JOIN resource_binding s ON s.workspace_id=a.workspace_id AND s.subscription_id=a.subscription_id
 WHERE a.workspace_id=$1 AND a.subscription_id=$2 AND a.kind='agent' AND a.package_key=$3 AND s.kind='squad' AND s.package_key=$4`, ws, id, role, team).Scan(&agent, &squad); e != nil {
			t.Fatal(role, e)
		}
		issue := fx.Issue(t, "FD-42", testutil.Cols{"status": "in_progress", "assignee_type": "squad", "assignee_id": squad})
		fx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": rt, "originator_user_id": testUserID, "accountable_user_id": testUserID})
		task, e := testHandler.TaskService.ClaimTask(t.Context(), parseUUID(agent))
		if e != nil || task == nil {
			t.Fatal(role, e)
		}
		return task
	}
	snapshot := func(task *db.AgentTaskQueue, general bool) string {
		t.Helper()
		res, e := testHandler.TaskService.TaskResources(t.Context(), parseUUID(ws), *task)
		if e != nil || len(res.Skills) == 0 {
			t.Fatal("missing resources", e)
		}
		for _, skill := range res.Skills {
			if skill.SnapshotID == "" || strings.HasPrefix(skill.Name, "gflight-speckit-general-") != general {
				t.Fatal("unexpected skill", skill.Name)
			}
		}
		return res.Skills[0].SnapshotID
	}
	const fe = "gflight-international-frontend"
	active := claim("product", fe)
	before := snapshot(active, false)
	if apply(map[string]any{"subscription_id": id, "revision": 1, "automatic": true}, head) != id {
		t.Fatal("subscription changed")
	}
	if snapshot(active, false) != before {
		t.Fatal("active task snapshot replaced")
	}
	if snapshot(claim("planning", fe), false) == before {
		t.Fatal("new task still sees old release")
	}
	snapshot(claim("general-product", "gflight-general-development"), true)
	var current string
	if err := testPool.QueryRow(t.Context(), original, ws, id).Scan(&current); err != nil || current != product {
		t.Fatalf("product binding replaced: %v", err)
	}
	for _, team := range []struct {
		key, leader string
		members     int
	}{
		{"gflight-international-frontend", "coordinator", 9}, {"gflight-general-development", "general-coordinator", 5},
	} {
		if dbfx.Count(t, `SELECT count(*) FROM resource_binding b JOIN squad s ON s.id=b.object_id AND s.workspace_id=b.workspace_id
 JOIN resource_binding leader ON leader.workspace_id=b.workspace_id AND leader.subscription_id=b.subscription_id AND leader.kind='agent' AND leader.object_id=s.leader_id
 JOIN squad_member m ON m.squad_id=s.id AND m.member_type='agent'
 JOIN resource_binding a ON a.workspace_id=b.workspace_id AND a.subscription_id=b.subscription_id AND a.kind='agent' AND a.object_id=m.member_id
 WHERE b.workspace_id=$1 AND b.kind='squad' AND b.subscription_id=$2 AND b.package_key=$3 AND leader.package_key=$4 AND s.handoff_mode='direct'
 AND (a.package_key LIKE 'general-%')=($3='gflight-general-development')`, ws, id, team.key, team.leader) != team.members {
			t.Fatalf("unexpected members for %s", team.key)
		}
	}
}
