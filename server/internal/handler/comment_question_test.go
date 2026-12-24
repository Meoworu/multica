package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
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

	// A lost response must not create another reply or another run.
	req := newRequest(http.MethodPost, "/api/comments/"+question.ID+"/question-answer", map[string]any{
		"reply_id": answered.ReplyID, "answers": []map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}},
	})
	var replay AnswerCommentQuestionResponse
	testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(req, "commentId", question.ID)).Want(http.StatusOK).JSON(&replay)
	if replay.Answer.ID != answered.Answer.ID {
		t.Fatal("replay replaced answer")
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

// A plain reply under an open question is discussion: it must not start the
// asking agent. The answer that follows does, exactly once.
func TestAgentQuestionDiscussionDoesNotStartTheAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":   "Can we discuss FD-447631 before making a decision?",
		"parent_id": question.ID,
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 0 {
		t.Fatalf("discussion under an open question started %d runs", n)
	}

	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}}).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("expected one follow-up run for the answer, got %d", n)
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

func TestDiscussesOpenQuestionOnlyJudgesFreshReplies(t *testing.T) {
	open := &db.Comment{Question: []byte(`{"questions":[]}`)}
	answered := &db.Comment{Question: []byte(`{"questions":[]}`), QuestionAnsweredAt: pgtype.Timestamptz{Valid: true}}
	fresh := commentTriggerComputeOptions{FreshReply: true}
	if !discussesOpenQuestion(open, fresh) {
		t.Fatal("a fresh reply under an open question is discussion")
	}
	if discussesOpenQuestion(answered, fresh) || discussesOpenQuestion(open, commentTriggerComputeOptions{FreshReply: true, QuestionAnswer: true}) {
		t.Fatal("an answered question or the answer itself is not discussion")
	}
	// A replay never re-judges: the question may have been answered,
	// reopened and answered again since the reply was written.
	if discussesOpenQuestion(open, commentTriggerComputeOptions{}) {
		t.Fatal("replays must rely on the reply's recorded suppression")
	}
}

// A follow-up written after the question was answered is real input for the
// agent's run. Deleting the answer reopens the question and cancels that run;
// the follow-up must still come back, not be mistaken for discussion.
func TestAgentQuestionFollowUpSurvivesAnswerDeletion(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	// A discussion reply while the question is open records the asker as
	// not-to-start, so no replay ever starts it.
	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{"content": "checking with finance", "parent_id": question.ID})
	var discussion CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&discussion)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, discussion.ID, f.agentID); n != 1 {
		t.Fatal("discussion under an open question must record the asking agent as not-to-start")
	}

	var first AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&first)

	req = newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{"content": "also include the notes column", "parent_id": question.ID})
	var followUp CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&followUp)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, followUp.ID, f.agentID); n != 0 {
		t.Fatal("a reply under an answered question is not discussion")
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

func TestSuppressOpenQuestionAskerLeavesExplicitMentionsAlone(t *testing.T) {
	asker := parseUUID("00000000-0000-4000-8000-0000000000a1")
	open := &db.Comment{AuthorType: "agent", AuthorID: asker, Question: []byte(`{"questions":[]}`)}
	if got := suppressOpenQuestionAsker(open, "let me check", false, nil); len(got) != 1 || got[0] != asker {
		t.Fatalf("plain discussion must record the asker, got %v", got)
	}
	for _, content := range []string{
		"[@Asker](mention://agent/00000000-0000-4000-8000-0000000000a1) go ahead",
		"[@Squad](mention://squad/00000000-0000-4000-8000-0000000000b2) go ahead",
		"[@Other](mention://agent/00000000-0000-4000-8000-0000000000c3) take this",
	} {
		if got := suppressOpenQuestionAsker(open, content, false, nil); len(got) != 0 {
			t.Fatalf("a reply that names an agent or squad routes by its mentions; recorded %v for %q", got, content)
		}
	}
	unchecked := []pgtype.UUID{parseUUID("00000000-0000-4000-8000-0000000000d4")}
	if got := suppressOpenQuestionAsker(open, "let me check", false, unchecked); len(got) != 2 || got[0] != unchecked[0] {
		t.Fatalf("the author's own unchecked agents must stay, got %v", got)
	}
	if got := suppressOpenQuestionAsker(open, "answer", true, nil); len(got) != 0 {
		t.Fatal("the answer itself is never suppressed")
	}
}

// Naming the asking agent under its open question is a direct request: it
// starts the agent, now and on replay.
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
	if answered.AgentStarted {
		t.Fatal("queued is not yet running")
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

func TestQuestionManagedAndConcurrent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", f.issueID)
	dbfx.Cleanup(t, "DELETE FROM demand_workspace WHERE id=$1", f.issueID)
	answers := []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}
	dbfx.Exec(t, `INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,run_id,phase,status,state)
 VALUES($1,$2,$1,$1,$3,$1,'fixture',$1,'direct','FD-1','test','squad',$1,'planning','awaiting_user',jsonb_build_object('question_id',$1::uuid))`, f.issueID, testWorkspaceID, testUserID)
	q := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	var pending map[string][]string
	list := newRequest("GET", "/api/issues/pending-questions", nil)
	list = list.WithContext(middleware.SetMemberContext(list.Context(), testWorkspaceID, db.Member{}))
	testutil.Call(t, testHandler.ListPendingQuestions, list).Want(200).JSON(&pending)
	if len(pending[f.issueID]) != 2 || !slices.Contains(pending[f.issueID], "demand-question-"+f.issueID) {
		t.Fatalf("wrong pending targets %v", pending)
	}
	for _, pair := range [][2]string{{"awaiting_user", "choice"}, {"verifying", "path"}, {"awaiting_user", "report"}, {"verifying", "environment"}, {"verifying", "paused"}, {"deferred", "deferred"}} {
		dbfx.Exec(t, `UPDATE demand_workspace SET status=$2,state=jsonb_build_object('manual',jsonb_build_object('stage',$3::text,'round',3)) WHERE id=$1`, f.issueID, pair[0], pair[1])
		pending = nil
		testutil.Call(t, testHandler.ListPendingQuestions, list).Want(200).JSON(&pending)
		if len(pending[f.issueID]) != 2 || !slices.Contains(pending[f.issueID], "demand-question-manual-"+f.issueID+"-3-"+pair[1]) {
			t.Fatalf("wrong manual target %v", pending)
		}
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", f.taskID)
	codes := make(chan int, 2)
	for range 2 {
		go func() { codes <- answerQuestion(t, q.ID, answers).Code }()
	}
	a, b := <-codes, <-codes
	if a+b != 201+409 || questionTaskCount(t, f.issueID, f.agentID) != 1 {
		t.Fatal(a, b)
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
	if response.AgentStarted || questionTaskCount(t, f.issueID, f.agentID) != 0 {
		t.Fatal("blocked question started")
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

func TestQuestionDeliveryAfterRunExit(t *testing.T) {
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", f.issueID)
	dbfx.Cleanup(t, "DELETE FROM issue_question WHERE issue_id=$1", f.issueID)
	ctx := t.Context()
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(f.issueID))
	if err != nil {
		t.Fatal(err)
	}
	body := exportQuestionBody(f.triggerID)
	body["type"] = "stage_question"
	var staged struct {
		ID string `json:"question_id"`
	}
	for range 2 {
		request := agentRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body, f.agentID, f.taskID)
		request.Header.Set("Idempotency-Key", "ask-"+f.taskID)
		testutil.Call(t, testHandler.CreateComment, withURLParam(request, "id", f.issueID)).Want(http.StatusAccepted).JSON(&staged)
	}
	p, err := testHandler.Queries.FindIssueQuestion(ctx, db.FindIssueQuestionParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, Source: "agent", AskKey: f.taskID + "/ask-" + f.taskID})
	if err != nil || p.ID.String() != staged.ID || p.CommentID.Valid || p.Delivery != "pending" {
		t.Fatalf("invalid stage: %v", err)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", f.taskID)
	req := newRequest("POST", "/api/issues/"+f.issueID+"/questions/"+p.ID.String()+"/retry", nil)
	retry := protocol.QuestionRetry{Step: "delivery", Attempt: 1, RequestID: "retry"}
	if _, err = testHandler.retryStagedQuestion(req, issue, p.ID, dbid.NewV7(), retry); err == nil {
		t.Fatal("unauthorized delivery")
	}
	for range 2 {
		if ok, e := testHandler.retryStagedQuestion(req, issue, p.ID, issue.CreatorID, retry); !ok || e != nil {
			t.Fatalf("retry: %t %v", ok, e)
		}
	}
	var count int
	if err = testPool.QueryRow(ctx, "SELECT count(*) FROM comment WHERE issue_id=$1 AND source_task_id=$2 AND parent_id=$3 AND question IS NOT NULL", issue.ID, p.SourceTask, f.triggerID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unexpected delivery count %d: %v", count, err)
	}
}

func TestQuestionTerminalEnvelopeScope(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", f.issueID)
	dbfx.Cleanup(t, "DELETE FROM issue_question WHERE issue_id=$1", f.issueID)
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	q := protocol.QuestionEnvelope{Task: f.taskID, Issue: f.issueID, Parent: f.triggerID, Key: "offline"}
	data, _ := json.Marshal(exportQuestionBody(f.triggerID)["question"])
	if err = json.Unmarshal(data, &q.Payload); err != nil {
		t.Fatal(err)
	}
	foreign := q
	foreign.Issue = dbid.NewV7().String()
	foreign.Key = "wrong-issue"
	r := newRequest("POST", "/api/daemon/tasks/"+f.taskID+"/pending-questions", nil)
	for range 2 {
		if err = testHandler.stageTaskEnvelopes(r, task, testWorkspaceID, []protocol.QuestionEnvelope{q, foreign}); err != nil {
			t.Fatal(err)
		}
	}
	var valid bool
	if err = testPool.QueryRow(t.Context(), `SELECT count(*)=1 AND bool_and(ask_key=$2 AND delivery='pending' AND comment_id IS NULL) FROM issue_question WHERE issue_id=$1`, f.issueID, f.taskID+"/offline").Scan(&valid); err != nil || !valid {
		t.Fatalf("outbox replay crossed issue or sent without authorization: %v", err)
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

func TestOrdinaryQuestionUsesInvocationPermissionAndActualRespondent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", f.issueID)
	creator := dbfx.User(t, "Question creator", "question-creator@multica.test")
	dbfx.Exec(t, "UPDATE issue SET creator_id=$2 WHERE id=$1", f.issueID, creator)
	q := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	page := func(user string) protocol.QuestionCard {
		p, err := testHandler.TaskService.QuestionPage(t.Context(), db.ListIssueQuestionsParams{WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(f.issueID)}, parseUUID(user))
		if err != nil || len(p.Items) != 1 {
			t.Fatal(p, err)
		}
		return p.Items[0]
	}
	if !page(testUserID).CanAnswer {
		t.Fatal("agent owner cannot answer")
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", f.taskID)
	answerQuestion(t, q.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(201)
	if reply := page(creator).Reply; reply == nil || reply.Actor != testUserID {
		t.Fatal(reply)
	}
}
