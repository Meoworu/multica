package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConfirmationHistoryRoles(t *testing.T) {
	for role, allowed := range map[string]bool{"owner": true, "admin": true, "member": false, "guest": false} {
		if roleAllowed(role, "owner", "admin") != allowed {
			t.Fatal(role)
		}
	}
}

func TestConfirmationIssueCancellation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	ctx := t.Context()
	project := createWorkflowTestProject(t, "Confirmation cancellation")
	agent := createHandlerTestAgent(t, "Cancellation agent", []byte("[]"))
	issue := insertAgentAssignedIssue(t, agent, 92864, "Cancellation")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE issue SET project_id=$2,status='awaiting_confirmation' WHERE id=$1", issue, project)
	t.Cleanup(func() {
		for _, table := range []string{"confirmation_event", "confirmation_notice", "demand_workspace"} {
			if _, err := testPool.Exec(context.Background(), "DELETE FROM "+table+" WHERE issue_id=$1", issue); err != nil {
				t.Error(err)
			}
		}
	})
	exec(`INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,run_id,phase,status,state)
 VALUES($1,$2,$1,$3,$4,$1,'fixture',$1,'direct','FD-1','test','squad',$1,'planning','awaiting_user',jsonb_build_object('confirm_version',1,'question','Choose','question_id',$1::uuid,'confirmation','{"version":1,"kind":"ask"}'::jsonb))`, issue, testWorkspaceID, project, testUserID)
	exec(`INSERT INTO confirmation_notice(workspace_id,issue_id,demand_id,run_id,question_id) VALUES($1,$2,$2,$2,$2)`, testWorkspaceID, issue)
	w := httptest.NewRecorder()
	req := newRequest("PUT", "/api/issues/"+issue, map[string]any{"status": "cancelled"})
	testHandler.UpdateIssue(w, withURLParam(req, "id", issue))
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	var closed bool
	if err := testPool.QueryRow(ctx, `SELECT d.status='released' AND d.active_task_id IS NULL AND n.due_at IS NULL AND n.comment_id IS NULL AND i.status='cancelled'
 FROM demand_workspace d JOIN confirmation_notice n ON n.demand_id=d.id JOIN issue i ON i.id=d.issue_id WHERE d.id=$1`, issue).Scan(&closed); err != nil || !closed {
		t.Fatal("incomplete cancellation", err)
	}
}
