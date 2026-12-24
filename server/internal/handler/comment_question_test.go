package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func exportQuestionBody(parentID string) map[string]any {
	return map[string]any{
		"content":   "The filter decides how the export is built.",
		"parent_id": parentID,
		"question": map[string]any{
			"questions": []map[string]any{{
				"id":    "scope",
				"title": "Which orders should the export include?",
				"options": []map[string]any{
					{"id": "filtered", "label": "Current filter", "recommended": true},
					{"id": "all", "label": "All orders"},
				},
			}},
		},
	}
}

func answerQuestion(t *testing.T, commentID string, answers []map[string]any) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/comments/"+commentID+"/question-answer", map[string]any{"answers": answers})
	return testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(req, "commentId", commentID))
}

// The whole exchange: an agent run asks under its trigger comment, a member
// answers once, the answer is the member's reply under the question, and it
// starts exactly the asking agent with the answer as its trigger comment.
func TestAgentQuestionAnswerStartsTheAskingAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	if len(question.Question) == 0 {
		t.Fatalf("question payload missing from response: %+v", question)
	}
	if !strings.HasPrefix(question.Content, "The filter decides how the export is built.\n\n**Which orders should the export include?**") {
		t.Fatalf("content should carry the text and the Markdown copy, got %q", question.Content)
	}
	var stored struct {
		Text      string `json:"text"`
		Questions []struct {
			Type       string `json:"type"`
			AllowOther *bool  `json:"allow_other"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(question.Question, &stored); err != nil {
		t.Fatalf("decode stored question: %v", err)
	}
	if stored.Text == "" || stored.Questions[0].Type != "single" || stored.Questions[0].AllowOther == nil {
		t.Fatalf("stored question not normalized: %s", question.Question)
	}

	// The asking run ends, as the brief tells it to.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{
		{"question_id": "scope", "option_ids": []string{"filtered"}},
	}).Want(http.StatusCreated).JSON(&answered)

	if answered.Question.QuestionAnsweredAt == nil || answered.Question.QuestionAnswerCommentID == nil ||
		*answered.Question.QuestionAnswerCommentID != answered.Answer.ID {
		t.Fatalf("question not marked answered by this answer: %+v", answered.Question)
	}
	if answered.Answer.ParentID == nil || *answered.Answer.ParentID != question.ID || answered.Answer.AuthorType != "member" {
		t.Fatalf("answer must be the member's reply under the question: %+v", answered.Answer)
	}
	if len(answered.Answer.QuestionAnswer) == 0 || !strings.Contains(answered.Answer.Content, "Current filter (`filtered`)") {
		t.Fatalf("answer content/payload wrong: %q %s", answered.Answer.Content, answered.Answer.QuestionAnswer)
	}

	queued := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND trigger_comment_id = $3 AND status IN ('queued', 'dispatched')
	`, f.issueID, f.agentID, answered.Answer.ID)
	if queued != 1 {
		t.Fatalf("expected one follow-up run for the asking agent, got %d", queued)
	}

	// The first answer wins; a second submit gets the question as it stands.
	resp := answerQuestion(t, question.ID, []map[string]any{
		{"question_id": "scope", "option_ids": []string{"all"}},
	}).Want(http.StatusConflict)
	if !strings.Contains(resp.Body.String(), answered.Answer.ID) {
		t.Fatalf("409 should carry the accepted answer, got %s", resp.Body)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE parent_id = $1`, question.ID); n != 1 {
		t.Fatalf("expected exactly one answer comment, got %d", n)
	}
}

func TestAgentQuestionRequestsAreGuarded(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	t.Run("a member cannot post a question", func(t *testing.T) {
		req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", exportQuestionBody(f.triggerID))
		testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusForbidden)
	})

	t.Run("an invalid question names the problem", func(t *testing.T) {
		body := exportQuestionBody(f.triggerID)
		body["question"].(map[string]any)["questions"].([]map[string]any)[0]["options"] = []map[string]any{{"id": "only", "label": "Only"}}
		req := agentRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body, f.agentID, f.taskID)
		resp := testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusBadRequest)
		if !strings.Contains(resp.Body.String(), "options") {
			t.Fatalf("400 should name the options, got %s", resp.Body)
		}
	})

	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))

	t.Run("an agent cannot answer", func(t *testing.T) {
		req := agentRequest(http.MethodPost, "/api/comments/"+question.ID+"/question-answer",
			map[string]any{"answers": []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}},
			f.agentID, f.taskID)
		testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(req, "commentId", question.ID)).Want(http.StatusForbidden)
	})

	t.Run("an answer must answer every question with a real option", func(t *testing.T) {
		answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"nope"}}}).Want(http.StatusBadRequest)
		answerQuestion(t, question.ID, nil).Want(http.StatusBadRequest)
	})

	t.Run("a plain comment cannot be answered", func(t *testing.T) {
		answerQuestion(t, f.triggerID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusBadRequest)
	})

	t.Run("a question cannot be edited", func(t *testing.T) {
		req := agentRequest(http.MethodPut, "/api/comments/"+question.ID, map[string]any{"content": "changed"}, f.agentID, f.taskID)
		testutil.Call(t, testHandler.UpdateComment, withURLParam(req, "commentId", question.ID)).Want(http.StatusConflict)
	})

	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE parent_id = $1`, question.ID); n != 0 {
		t.Fatalf("rejected answers must not leave comments, got %d", n)
	}
}

func questionTaskCount(t *testing.T, issueID, agentID string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status IN ('queued', 'dispatched')`, issueID, agentID)
}

// Someone who may not start the asking agent must not be able to close its
// question: the card stays open for someone who can.
func TestAgentQuestionAnswerNeedsPermissionToStartTheAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	answer := []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}

	// A private agent owned by someone else.
	otherOwner := dbfx.User(t, "Question owner", "question-owner@multica.test")
	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'private', owner_id = $2 WHERE id = $1`, f.agentID, otherOwner)
	answerQuestion(t, question.ID, answer).Want(http.StatusForbidden)

	// An archived agent cannot continue either.
	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'public_to', owner_id = $2, archived_at = now() WHERE id = $1`, f.agentID, testUserID)
	answerQuestion(t, question.ID, answer).Want(http.StatusConflict)

	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE parent_id = $1`, question.ID); n != 0 {
		t.Fatalf("refused answers must not leave comments, got %d", n)
	}
	if answered := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NOT NULL`, question.ID); answered != 0 {
		t.Fatal("a refused answer must leave the question open")
	}

	// The owner can still answer once the agent is back.
	dbfx.Exec(t, `UPDATE agent SET archived_at = NULL WHERE id = $1`, f.agentID)
	answerQuestion(t, question.ID, answer).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("expected one follow-up run, got %d", n)
	}
}

func TestAgentQuestionPlainReplyStartsTheAskingAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":   "Can we discuss FD-447631 before making a decision?",
		"parent_id": question.ID,
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("expected one ordinary reply, got %d runs", n)
	}
	if dbfx.Count(t, "SELECT count(*) FROM comment WHERE id=$1 AND question_answered_at IS NULL", question.ID) != 1 {
		t.Fatal("ordinary discussion must not answer the question")
	}
}

// Deleting the accepted answer cancels its run, so the question opens again
// and takes a new answer.
func TestAgentQuestionReopensWhenAnswerIsDeleted(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var first AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&first)

	del := newRequest(http.MethodDelete, "/api/comments/"+first.Answer.ID, nil)
	testutil.Call(t, testHandler.DeleteComment, withURLParam(del, "commentId", first.Answer.ID)).Want(http.StatusNoContent)

	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL AND question_answer_comment_id IS NULL`, question.ID); open != 1 {
		t.Fatal("deleting the answer must reopen the question")
	}
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 0 {
		t.Fatalf("the deleted answer's run must be cancelled, got %d queued", n)
	}
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}}).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("expected one run for the new answer, got %d", n)
	}
}

func TestAgentQuestionFollowUpSurvivesAnswerDeletion(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	// A reply where the author explicitly chose "don't start" stays suppressed
	// across later answer deletions and replays.
	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":            "checking with finance",
		"parent_id":          question.ID,
		"suppress_agent_ids": []string{f.agentID},
	})
	var discussion CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&discussion)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, discussion.ID, f.agentID); n != 1 {
		t.Fatal("author-suppressed reply must record the asking agent as not-to-start")
	}

	var first AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&first)

	req = newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{"content": "also include the notes column", "parent_id": question.ID})
	var followUp CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&followUp)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, followUp.ID, f.agentID); n != 0 {
		t.Fatal("a reply under an answered question must not be suppressed")
	}

	del := newRequest(http.MethodDelete, "/api/comments/"+first.Answer.ID, nil)
	testutil.Call(t, testHandler.DeleteComment, withURLParam(del, "commentId", first.Answer.ID)).Want(http.StatusNoContent)

	carried := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status IN ('queued', 'dispatched')
		  AND (trigger_comment_id = $3 OR $3::uuid = ANY(coalesced_comment_ids))
	`, f.issueID, f.agentID, followUp.ID)
	if carried != 1 {
		t.Fatalf("the follow-up must survive the answer's deletion, got %d runs carrying it", carried)
	}
	suppressedCarried := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status IN ('queued', 'dispatched')
		  AND (trigger_comment_id = $3 OR $3::uuid = ANY(coalesced_comment_ids))
	`, f.issueID, f.agentID, discussion.ID)
	if suppressedCarried != 0 {
		t.Fatalf("author-suppressed reply must stay suppressed after answer deletion, got %d runs", suppressedCarried)
	}
}

// Taking an answer back after its agent failed to start reopens the question
// in the same commit as the delete, even when the request is already gone.
func TestWithdrawQuestionAnswerReopensAtomically(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&answered)

	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.issueID))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := testHandler.Queries.GetComment(context.Background(), parseUUID(answered.Answer.ID))
	if err != nil {
		t.Fatal(err)
	}
	// The start failed: no run carries the answer.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE trigger_comment_id = $1`, answer.ID)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	ctx, stop := context.WithTimeout(context.WithoutCancel(gone), questionFollowUpTimeout)
	defer stop()
	if err := testHandler.withdrawQuestionAnswer(ctx, issue, questionAgent(t, f.agentID), answer); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); open != 1 {
		t.Fatal("withdrawing the answer must reopen the question")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1`, answer.ID); n != 0 {
		t.Fatal("the withdrawn answer must be gone")
	}
}

func TestAgentQuestionExplicitMentionStillStartsTheAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":   agentMention("Asker", f.agentID) + " skip the question, export everything",
		"parent_id": question.ID,
	})
	var reply CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&reply)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, reply.ID, f.agentID); n != 0 {
		t.Fatal("an explicit mention of the asker must not be recorded as not-to-start")
	}
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("an explicit mention must start the asker, got %d runs", n)
	}
}

// A run that took the answer while it was being withdrawn (a completion
// replay of the asking run can) wins: the answer stands, the question stays
// answered, and the run keeps its trigger.
func TestWithdrawQuestionAnswerKeepsAnAnswerARunTook(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&answered)
	if !answered.AgentStarted {
		t.Fatal("the queued agent did not take the answer")
	}

	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.issueID))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := testHandler.Queries.GetComment(context.Background(), parseUUID(answered.Answer.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := testHandler.withdrawQuestionAnswer(context.Background(), issue, questionAgent(t, f.agentID), answer); !errors.Is(err, errAnswerTaken) {
		t.Fatalf("withdraw must yield to the run carrying the answer, got %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1`, answer.ID); n != 1 {
		t.Fatal("the answer a run took must stay")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE trigger_comment_id = $1 AND status = 'queued'`, answer.ID); n != 1 {
		t.Fatal("the run must keep its trigger")
	}
	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); open != 0 {
		t.Fatal("the question must stay answered")
	}
}

func questionAgent(t *testing.T, agentID string) db.Agent {
	t.Helper()
	agent, err := testHandler.Queries.GetAgent(context.Background(), parseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

// A run that already received the answer and finished has acted on it:
// withdrawing the answer then would have the agent act on a second answer.
func TestWithdrawQuestionAnswerKeepsAnAnswerAFinishedRunReceived(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&answered)
	// The run took the answer and finished.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now(), delivered_comment_ids = ARRAY[trigger_comment_id] WHERE trigger_comment_id = $1`, answered.Answer.ID)

	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.issueID))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := testHandler.Queries.GetComment(context.Background(), parseUUID(answered.Answer.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := testHandler.withdrawQuestionAnswer(context.Background(), issue, questionAgent(t, f.agentID), answer); !errors.Is(err, errAnswerTaken) {
		t.Fatalf("an answer a finished run received must stand, got %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1`, answer.ID); n != 1 {
		t.Fatal("the delivered answer must stay")
	}
}

func TestQuestionWithBlockerDefers(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", f.issueID)
	q := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", f.taskID)
	prerequisite := blockerTestIssue(t, map[string]any{"status": "todo"})
	updateIssueForTest(t, f.issueID, map[string]any{"blocked_by": []string{prerequisite.ID}}).Want(200)
	var response AnswerCommentQuestionResponse
	answerQuestion(t, q.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(201).JSON(&response)
	if !response.AgentStarted || questionTaskCount(t, f.issueID, f.agentID) != 0 {
		t.Fatal("answer must be deferred until the blocker clears")
	}
	promote := func() {
		if _, err := testHandler.Queries.PromoteDueDeferredTasksForRuntime(t.Context(), parseUUID(f.runtimeID)); err != nil {
			t.Fatal(err)
		}
	}
	promote()
	if questionTaskCount(t, f.issueID, f.agentID) != 0 {
		t.Fatal("premature promotion")
	}
	updateIssueForTest(t, prerequisite.ID, map[string]any{"status": "done"}).Want(200)
	promote()
	if questionTaskCount(t, f.issueID, f.agentID) != 1 {
		t.Fatal("did not resume")
	}
}

func TestDismissOrdinaryQuestionDoesNotStartAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	q := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	req := newRequest(http.MethodPost, "/api/comments/"+q.ID+"/question-dismiss", nil)
	testutil.Call(t, testHandler.DismissCommentQuestion, withURLParam(req, "commentId", q.ID)).Want(200)
	answerQuestion(t, q.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(409)
	if questionTaskCount(t, f.issueID, f.agentID) != 0 {
		t.Fatal("dismissal started an agent")
	}
}
