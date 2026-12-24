package handler

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestFrontendReviewHandoff(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	for _, early := range []bool{true, false} {
		t.Run(map[bool]string{true: "mention-first", false: "receipt-first"}[early], func(t *testing.T) {
			project := dbfx.Project(t, "Review fixture")
			f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
			dbfx.Exec(t, "UPDATE issue SET project_id=$2 WHERE id=$1", f.issueID, project)
			dbfx.Exec(t, `INSERT INTO resource_binding(workspace_id,subscription_id,kind,package_key,object_id,upstream) VALUES($1,$2,'squad','gflight-international-frontend',$3,'{}')`, testWorkspaceID, f.issueID, f.squadID)
			dbfx.Cleanup(t, "DELETE FROM demand_workspace WHERE id=$1", f.issueID)
			dbfx.Cleanup(t, "DELETE FROM resource_binding WHERE subscription_id=$1", f.issueID)
			dbfx.Exec(t, `INSERT INTO resource_binding(workspace_id,subscription_id,kind,package_key,object_id,upstream) VALUES($1,$2,'agent','review',$3,'{}')`, testWorkspaceID, f.issueID, f.memberB)
			dbfx.Exec(t, `INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,run_id,phase,status,state,active_task_id)
 VALUES($1,$2,$1,$5,$3,$1,'fixture',$1,'direct','FD-1','test','squad',$1,'developer','active',jsonb_build_object('last_direct_task',$4::uuid,'candidate_tree',repeat('a',40),'squad',$6::uuid),$4)`, f.issueID, testWorkspaceID, testUserID, f.memberATask, project, f.squadID)
			receipt := func() {
				dbfx.Exec(t, "UPDATE demand_workspace SET status='ready',active_task_id=NULL WHERE id=$1", f.issueID)
			}
			if !early {
				receipt()
			}
			f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" PASS")
			claim := func() (*db.AgentTaskQueue, error) {
				return testHandler.TaskService.ClaimTask(t.Context(), parseUUID(f.memberB))
			}
			if early {
				if got, err := claim(); err != nil || got != nil || f.queuedTasks(t, f.memberB) != 1 {
					t.Fatal("claimed before developer receipt", got, err)
				}
				receipt()
			}
			// Two daemon polls can race once the developer receipt arrives.
			type result struct {
				task *db.AgentTaskQueue
				err  error
			}
			claims := make(chan result, 2)
			for range 2 {
				go func() { task, err := claim(); claims <- result{task, err} }()
			}
			a, b := <-claims, <-claims
			if a.err != nil || b.err != nil || (a.task == nil) == (b.task == nil) {
				t.Fatal("expected one review claim", a.err, b.err)
			}
			task := a.task
			if task == nil {
				task = b.task
			}
			bind := func() error {
				c, err := testHandler.TaskService.ClaimDemand(t.Context(), parseUUID(testWorkspaceID), *task, "fixture")
				if err == nil && (c == nil || c.RoleKey != "review" || c.TaskID != task.ID.String() || c.RunID != f.issueID) {
					t.Fatal("review was not bound to the original run", c, task.UsageSquadID, task.TriggerCommentID, task.IsLeaderTask)
				}
				return err
			}
			dbfx.Exec(t, "UPDATE resource_binding SET withdrawn=true WHERE subscription_id=$1 AND kind='agent'", f.issueID)
			if err := bind(); err == nil {
				t.Fatal("withdrawn reviewer claimed")
			}
			dbfx.Exec(t, "UPDATE resource_binding SET withdrawn=false WHERE subscription_id=$1 AND kind='agent'", f.issueID)
			if err := bind(); err != nil {
				t.Fatal(err)
			}
			if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND context ? 'ordinary_claim_id'", task.ID) != 0 {
				t.Fatal("downgraded to ordinary task")
			}
		})
	}
}
