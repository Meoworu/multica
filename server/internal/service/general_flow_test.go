package service

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/testutil"
	"testing"
)

func TestGeneralFlowCompletionPreservesEvidence(t *testing.T) {
	for _, report := range []string{"continue", "recheck", "return", "GATE: PASS", "GATE: BLOCKED"} {
		t.Run(report, func(t *testing.T) {
			f, s, issue, agent := wakeFixture(t)
			f.Exec(t, "UPDATE issue SET status='in_review' WHERE id=$1", issue)
			id := parseTestUUID(t, f.Task(t, agent, testutil.Cols{"status": "running", "issue_id": issue, "workflow_step": "in_review", "runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")}))
			evidence, _ := json.Marshal(map[string]any{"output": report, "verdict": "PASS", "next": "done", "extra": true})
			for _, first := range []bool{true, false} {
				task, changed, err := s.Tasks.CompleteTaskWithTransition(t.Context(), id, evidence, "", "", "", false, "", "")
				if err != nil || changed != first {
					t.Fatalf("transition %v: %v", changed, err)
				}
				var saved map[string]any
				if err = json.Unmarshal(task.Result, &saved); err != nil || saved["output"] != report || saved["extra"] != true {
					t.Fatalf("evidence lost: %s", task.Result)
				}
			}
			current, err := f.q.GetIssue(t.Context(), issue)
			if err != nil || current.Status != "in_review" {
				t.Fatalf("completion changed step: %s %v", current.Status, err)
			}
		})
	}
}
