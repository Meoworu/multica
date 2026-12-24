package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestFrontendReviewHandoff(t *testing.T) {
	seedTestCatalog(t)
	agent := seededReadyAgentID(t)
	project := deliveryProject(t, "Review fixture", agent)
	setColumnHandoff(t, project, "in_review", handToAgent(agent, "Inspect the evidence.")).Want(http.StatusOK)
	for _, tc := range []struct{ name, report, target string }{
		{"continue", "GATE: BLOCKED", "done"},
		{"investigate", "No verdict; inspect the missing evidence.", "blocked"},
		{"return", "GATE: PASS", "in_progress"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issue := dbfx.Issue(t, tc.name, testutil.Cols{"project_id": project, "status": "todo"})
			dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
			updateIssueForTest(t, issue, map[string]any{"status": "in_review"}).Want(http.StatusOK)
			var task string
			dbfx.QueryRow(t, "SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2", issue, agent).Scan(&task)
			dbfx.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", task)
			c := postAgentComment(t, issue, agent, task, map[string]any{"content": tc.report})
			if c.Content != tc.report || dbfx.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='in_review'", issue) != 1 || dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue) != 1 {
				t.Fatal("report was rewritten or triggered a handoff")
			}
			agentUpdateIssue(t, issue, agent, task, map[string]any{"status": tc.target, "verdict": "irrelevant"}).Want(http.StatusOK)
			if dbfx.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status=$2", issue, tc.target) != 1 {
				t.Fatal("explicit transition lost")
			}
			if tc.target == "in_progress" && dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND workflow_step='in_progress' AND status='queued'", issue) != 1 {
				t.Fatal("expected one rework run")
			}
		})
	}
}
