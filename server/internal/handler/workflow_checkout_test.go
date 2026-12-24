package handler

import (
	"github.com/multica-ai/multica/server/internal/testutil"
	"net/http"
	"testing"
)

func TestWorkflowCheckoutCreate(t *testing.T) {
	seedTestCatalog(t)
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	project := dbfx.Project(t, "Checkout project")
	other := dbfx.Project(t, "Unrelated project")
	var resource string
	dbfx.QueryRow(t, `INSERT INTO project_resource(project_id,workspace_id,resource_type,resource_ref,position) VALUES ($1,$2,'local_directory',$3,0) RETURNING id::text`, project, testWorkspaceID, localDirRef(t, "/workspace", "device", "worktree")).Scan(&resource)
	dbfx.Cleanup(t, "DELETE FROM project_resource WHERE id=$1", resource)
	input := map[string]any{"resource_id": resource, "branch": "feature/checkout"}
	create := func(projectID string) map[string]any {
		return map[string]any{"title": "Explicit checkout", "project_id": projectID, "checkout": input}
	}
	req := newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, create(other))
	testutil.Call(t, testHandler.CreateIssue, req).Want(http.StatusBadRequest)
	created := createIssueForTest(t, create(project))
	dbfx.Cleanup(t, "DELETE FROM resource_cycle WHERE issue_id=$1", created.ID)
	if dbfx.Count(t, `SELECT count(*) FROM resource_cycle WHERE issue_id=$1 AND checkout->>'resource_id'=$2 AND checkout->>'branch'='feature/checkout' AND checkout->>'daemon_id'='device'`, created.ID, resource) != 1 {
		t.Fatal("checkout was not bound to the issue cycle")
	}
	input["branch"] = ""
	pendingInput := create(project)
	pendingInput["title"] = "Agent branch"
	pending := createIssueForTest(t, pendingInput)
	dbfx.Cleanup(t, "DELETE FROM resource_cycle WHERE issue_id=$1", pending.ID)
	if dbfx.Count(t, `SELECT count(*) FROM resource_cycle WHERE issue_id=$1 AND checkout->>'resource_id'=$2`, pending.ID, resource) != 1 {
		t.Fatal("lost directory")
	}
	ordinary := createIssueForTest(t, map[string]any{"title": "FD-12345", "project_id": project})
	if dbfx.Count(t, "SELECT count(*) FROM resource_cycle WHERE issue_id=$1 AND checkout IS NOT NULL", ordinary.ID) != 0 {
		t.Fatal("issue text became a checkout")
	}
}
