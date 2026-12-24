package handler

import (
	"net/http"
	"testing"
)

func TestWorkflowQuestionAfterHandoff(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", f.issueID)
	dbfx.Exec(t, "UPDATE agent_task_queue SET workflow_step=(SELECT status FROM issue WHERE id=$1) WHERE id=$2", f.issueID, f.taskID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, "UPDATE issue SET status=CASE WHEN status='in_review' THEN 'todo' ELSE 'in_review' END WHERE id=$1", f.issueID)
	before := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", f.issueID)
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusConflict)
	if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", f.issueID) != before ||
		dbfx.Count(t, "SELECT count(*) FROM comment WHERE parent_id=$1", question.ID) != 0 {
		t.Fatal("stale question wrote a reply or started a run")
	}
}
func TestWorkflowQuestionAfterReentry(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", f.issueID)
	dbfx.Exec(t, "UPDATE agent_task_queue SET workflow_step=(SELECT status FROM issue WHERE id=$1) WHERE id=$2", f.issueID, f.taskID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))

	dbfx.Exec(t, `INSERT INTO agent_task_queue(agent_id,runtime_id,issue_id,status,priority,created_at,workflow_step,context)
 SELECT agent_id,runtime_id,issue_id,'completed',priority,created_at+interval '1 second',workflow_step,'{"workflow_handoff_revision":2}'::jsonb FROM agent_task_queue WHERE id=$1`, f.taskID)
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusConflict)
}
