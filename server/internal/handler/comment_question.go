package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Agent questions (MUL-7067).
//
// An agent asks by posting an ordinary comment that carries a structured
// question (CreateComment with `question`). A member answers through
// AnswerCommentQuestion, which records the first valid answer on the question
// and posts it as the member's reply directly under the question comment.
// That reply is a normal comment, so the existing reply routing
// (routeReplyToParentAuthor) starts exactly the asking agent, and the answer
// text becomes that run's trigger comment.

// jsonOrNil returns a stored JSONB value for a response, or nil so the field
// is omitted when the column is NULL.
func jsonOrNil(b []byte) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return json.RawMessage(b)
}

// normalizeCommentQuestion validates a question from a create request. text
// is the request content, which becomes the text shown above the card. On
// failure it writes a 400 naming the problem and returns false.
func normalizeCommentQuestion(w http.ResponseWriter, in *agentquestion.Payload, text string) (agentquestion.Payload, []byte, bool) {
	p := *in
	if text != "" {
		p.Text = text
	}
	p.Text = sanitizeNullBytes(p.Text)
	question, err := agentquestion.Normalize(p)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid question: "+err.Error())
		return agentquestion.Payload{}, nil, false
	}
	encoded, err := json.Marshal(question)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode question")
		return agentquestion.Payload{}, nil, false
	}
	return question, encoded, true
}

// AnswerCommentQuestionRequest is the body of POST
// /api/comments/{commentId}/question-answer.
type AnswerCommentQuestionRequest struct {
	AuthorizationID string                 `json:"authorization_id,omitempty"`
	Revision        int64                  `json:"revision,omitempty"`
	ReplyID         string                 `json:"reply_id,omitempty"`
	Answers         []agentquestion.Answer `json:"answers"`
}

// AnswerCommentQuestionResponse returns both sides of the exchange so the
// client can update the card and append the answer without a refetch.
type AnswerCommentQuestionResponse struct {
	ReplyID  string          `json:"reply_id"`
	Question CommentResponse `json:"question"`
	Answer   CommentResponse `json:"answer"`
	// Queued and deferred dispatches have not started yet.
	AgentStarted bool `json:"agent_started"`
}

// AnswerCommentQuestion records a member's answer to an agent question.
//
// The first valid answer wins. The question row's conditional update and the
// answer comment's insert share one transaction, so two people answering at
// once produce one answer comment and one follow-up run; the second gets 409
// with the question as it now stands.
func (h *Handler) AnswerCommentQuestion(w http.ResponseWriter, r *http.Request) {
	h.answerCommentQuestion(w, r, pgtype.UUID{}, pgtype.UUID{})
}
func (h *Handler) answerCommentQuestion(w http.ResponseWriter, r *http.Request, cardID, linkedComment pgtype.UUID) {
	r = h.withWakeupActor(r)
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	commentUUID := linkedComment
	if !linkedComment.Valid {
		commentUUID, ok = parseUUIDOrBadRequest(w, chi.URLParam(r, "commentId"), "comment id")
	}
	if !ok {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	question, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID:          commentUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil || question.DeletedAt.Valid {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	// A comment in a private project the caller cannot see reads as missing,
	// exactly like an id that does not exist.
	if !h.requireIssueIDVisible(w, r, workspaceID, question.IssueID, http.StatusNotFound, "comment not found") {
		return
	}
	issue, ok := h.loadIssueForUser(w, r, uuidToString(question.IssueID))
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	var managed bool
	if err = h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT FROM issue_question WHERE workspace_id=$1 AND issue_id=$2 AND comment_id=$3 AND kind='coordinator')`, wsUUID, issue.ID, commentUUID).Scan(&managed); err != nil {
		writeError(w, 500, "cannot verify question")
		return
	}
	if managed != cardID.Valid || actorType != "member" {
		writeError(w, http.StatusForbidden, "only a member can answer a question")
		return
	}
	if issue.Status == "done" || issue.Status == "cancelled" || issue.Status == "closed" {
		writeError(w, 409, "issue is closed")
		return
	}
	if question.Question == nil {
		writeError(w, http.StatusBadRequest, "comment is not a question")
		return
	}
	// Only someone who may start the asking agent can close its question: an
	// accepted answer is a promise that the agent continues with it. Checked
	// before anything is written, so a refused answer leaves the card open for
	// someone who can (the same rule as replying to start that agent).
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          question.AuthorID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || question.AuthorType != "agent" || agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
		writeError(w, http.StatusConflict, "the agent that asked cannot continue right now")
		return
	}
	originatorUserID := h.invokeOriginatorFromRequest(r, actorType, actorID)
	if !h.canInvokeAgent(r.Context(), agent, actorType, actorID, originatorUserID, workspaceID) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return
	}

	var req AnswerCommentQuestionRequest
	if !decodeCommentRequest(w, r, &req) {
		return
	}
	if len(req.ReplyID) > 128 || cardID.Valid && (req.AuthorizationID == "" || req.Revision <= 0 || strings.TrimSpace(req.ReplyID) == "") {
		writeError(w, 400, "invalid authorization")
		return
	}
	var payload agentquestion.Payload
	if err := json.Unmarshal(question.Question, &payload); err != nil {
		slog.Warn("stored question payload unreadable", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to read question")
		return
	}
	for i := range req.Answers {
		req.Answers[i].Other = sanitizeNullBytes(req.Answers[i].Other)
	}
	answers, err := agentquestion.NormalizeAnswers(payload, req.Answers)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid answer: "+err.Error())
		return
	}
	content := agentquestion.RenderAnswer(payload, answers)
	if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(content, "")) {
		return
	}
	answerJSON, err := json.Marshal(agentquestion.AnswerPayload{
		QuestionCommentID: uuidToString(question.ID),
		Answers:           answers,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode answer")
		return
	}

	answerID := dbid.NewV7()
	type written struct {
		question db.Comment
		answer   db.CreateCommentRow
	}
	// CreateComment takes the issue row first and the conditional update takes
	// the question row second, keeping the issue -> comment lock order every
	// other comment write uses. When the question was answered or deleted in
	// the meantime the update matches nothing and the insert rolls back with
	// it.
	replyKey := answerID.String()
	if question.QuestionAnsweredAt.Valid {
		if req.ReplyID != "" {
			var found bool
			err = h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT FROM issue_question q JOIN issue_question_reply r ON r.workspace_id=q.workspace_id AND r.issue_id=q.issue_id AND r.question_id=q.id
 WHERE q.workspace_id=$1 AND q.issue_id=$2 AND q.comment_id=$3 AND r.actor_id=$4 AND r.reply_id=$5 AND r.digest=$6 AND r.comment_id=$7
 AND (q.kind='agent' OR (q.id=$8 AND q.authorization_id::text=$9 AND q.subject_revision=$10)))`, wsUUID, issue.ID, question.ID, parseUUID(actorID), req.ReplyID, fmt.Sprintf("%x", sha256.Sum256(answerJSON)), question.QuestionAnswerCommentID, cardID, req.AuthorizationID, req.Revision).Scan(&found)
			if err != nil {
				writeError(w, 500, "cannot verify saved answer")
				return
			}
			if found {
				original, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{ID: question.QuestionAnswerCommentID, WorkspaceID: wsUUID})
				if err == nil && !original.DeletedAt.Valid && original.IssueID == issue.ID {
					started, _ := answerTakenByRun(r.Context(), h.Queries, issue, agent, original.ID)
					writeJSON(w, http.StatusOK, AnswerCommentQuestionResponse{ReplyID: req.ReplyID, Question: h.questionCommentResponse(r, question), Answer: h.questionCommentResponse(r, original), AgentStarted: started})
					return
				}
			}
		}
		h.writeQuestionAlreadyAnswered(w, r, question)
		return
	}
	if req.ReplyID != "" {
		replyKey = req.ReplyID
	}
	result, err := wakeupWrite(h, r, func(q *db.Queries) (written, error) {
		if cardID.Valid {
			if _, err := q.LockCoordinatorQuestion(r.Context(), db.LockCoordinatorQuestionParams{WorkspaceID: wsUUID, IssueID: issue.ID, ID: cardID, ActorID: parseUUID(actorID), Revision: req.Revision, AuthKey: req.AuthorizationID}); err != nil {
				return written{}, err
			}
		}
		created, err := q.CreateComment(r.Context(), db.CreateCommentParams{
			ID:             answerID,
			IssueID:        issue.ID,
			WorkspaceID:    issue.WorkspaceID,
			AuthorType:     actorType,
			AuthorID:       parseUUID(actorID),
			Content:        content,
			Type:           "comment",
			ParentID:       question.ID,
			QuestionAnswer: answerJSON,
		})
		if err != nil {
			return written{}, err
		}
		marked, err := q.MarkCommentQuestionAnswered(r.Context(), db.MarkCommentQuestionAnsweredParams{
			AnswerCommentID: answerID,
			ID:              question.ID,
			WorkspaceID:     question.WorkspaceID,
		})
		if err != nil {
			return written{}, err
		}
		err = q.SaveOrdinaryReply(r.Context(), db.SaveOrdinaryReplyParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, CommentID: question.ID, ActorID: parseUUID(actorID), ReplyID: replyKey, AnswerID: answerID, Digest: fmt.Sprintf("%x", sha256.Sum256(answerJSON)), Snapshot: answerJSON})
		return written{question: marked, answer: created}, err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Answered or deleted between the read above and this write.
		current, getErr := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
			ID:          question.ID,
			WorkspaceID: question.WorkspaceID,
		})
		if getErr != nil || current.DeletedAt.Valid {
			writeError(w, http.StatusNotFound, "comment not found")
			return
		}
		h.writeQuestionAlreadyAnswered(w, r, current)
		return
	}
	if err != nil {
		slog.Warn("answer question failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to answer question")
		return
	}

	answer := result.answer.Comment()

	// The answer is committed. From here the work must finish even if the
	// client goes away, so it runs on contexts detached from the request.
	startCtx, cancelStart := context.WithTimeout(context.WithoutCancel(r.Context()), questionStartTimeout)
	defer cancelStart()

	// The answer is durable even when the original agent cannot start.
	triggers, _ := h.computeCommentAgentTriggers(startCtx, issue, answer.Content, &result.question, actorType, actorID, commentTriggerComputeOptions{
		ExcludeTriggerCommentID: answer.ID,
		OriginatorUserID:        originatorUserID,
		QuestionAnswer:          true,
		FreshReply:              true,
	})
	onlyAsker := triggers[:0]
	for _, trigger := range triggers {
		if trigger.Agent.ID == agent.ID {
			onlyAsker = append(onlyAsker, trigger)
		}
	}
	results := h.enqueueCommentAgentTriggers(startCtx, issue, answer.ID, onlyAsker)
	started := commentResultsTriggeredAgent(results)

	// Everything after the start attempt has its own deadline, so a start
	// that used up its time cannot also starve the follow-up.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), questionFollowUpTimeout)
	defer cancel()
	if !started {
		// The start may have failed only from our side: an enqueue that was
		// still committing when its deadline passed. A run that carries the
		// answer is a started agent.
		if taken, err := answerTakenByRun(ctx, h.Queries, issue, agent, answer.ID); err == nil && taken {
			started = true
		}
	}
	questionResp, answerResp := h.publishQuestionAnswer(r.WithContext(ctx), issue, result.question, result.answer, actorType, actorID)

	var root *db.Comment
	if rootRow, err := h.Queries.GetThreadRoot(ctx, db.GetThreadRootParams{
		CommentID:   question.ID,
		WorkspaceID: issue.WorkspaceID,
	}); err == nil {
		root = &rootRow
	}
	h.TaskService.AutoUnresolveThreadOnReply(ctx, root, workspaceID, actorType, actorID, h.wakeupSourceTaskID(r))

	slog.Info("question answered", append(logger.RequestAttrs(r),
		"question_comment_id", uuidToString(question.ID),
		"answer_comment_id", uuidToString(answer.ID),
		"issue_id", uuidToString(issue.ID),
	)...)
	writeJSON(w, http.StatusCreated, AnswerCommentQuestionResponse{
		ReplyID:      replyKey,
		Question:     questionResp,
		Answer:       answerResp,
		AgentStarted: started && results[uuidToString(agent.ID)].status == DispatchSteered,
	})
}

// questionStartTimeout bounds starting the asking agent after an answer
// commits. Reserve a separate budget to reconcile a lost response and
// publish the saved answer, even when the initial dispatch timed out.
const (
	questionStartTimeout    = 2 * time.Minute
	questionFollowUpTimeout = 30 * time.Second
)

// publishQuestionAnswer tells clients about an accepted answer: the question
// now answered, and the member's answer comment.
func (h *Handler) publishQuestionAnswer(r *http.Request, issue db.Issue, question db.Comment, created db.CreateCommentRow, actorType, actorID string) (CommentResponse, CommentResponse) {
	workspaceID := uuidToString(issue.WorkspaceID)
	answerResp := commentToResponse(created.Comment(), nil, nil)
	answerResp.IssueRevision = created.IssueRevision
	createdPayload := map[string]any{
		"comment":             answerResp,
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	}
	service.AddCommentIssueTouch(createdPayload, created.IssueUpdatedAt, created.IssueLastActivityAt)
	questionResp := h.questionCommentResponse(r, question)
	h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, map[string]any{"comment": questionResp})
	h.publish(protocol.EventCommentCreated, workspaceID, actorType, actorID, createdPayload)
	return questionResp, answerResp
}

// answerTakenByRun reports whether a run of the asking agent has taken the
// answer: one will act on it, or one already received it, even if that run
// has since finished. Only an answer no run ever took may be withdrawn and
// asked again; withdrawing one the agent already acted on would have it act
// on a second answer too.
func answerTakenByRun(ctx context.Context, q *db.Queries, issue db.Issue, agent db.Agent, answerID pgtype.UUID) (bool, error) {
	n, err := q.CountRunsTakingComment(ctx, db.CountRunsTakingCommentParams{
		IssueID:   issue.ID,
		AgentID:   agent.ID,
		CommentID: answerID,
	})
	return n > 0, err
}

// errAnswerTaken reports that a run took the answer while it was being
// withdrawn, so the answer stands and the agent has started.
var errAnswerTaken = errors.New("a run has taken the answer")

// withdrawQuestionAnswer takes back an answer whose agent could not be
// started. Nobody has been told about the answer yet. Deleting it goes
// through the comment delete transaction, which reopens the question in the
// same commit. Inside that transaction, with the answer row locked, it checks
// once more whether a run has taken the answer meanwhile (a completion replay
// of the asking run can): then the answer stands and errAnswerTaken is
// returned. A run cannot take the answer after that check, because linking a
// task to the answer waits for the row lock and then finds it gone. A
// transient store error is retried.
func (h *Handler) withdrawQuestionAnswer(ctx context.Context, issue db.Issue, agent db.Agent, answer db.Comment) error {
	taken := func(qtx *db.Queries, target db.Comment) error {
		taken, err := answerTakenByRun(ctx, qtx, issue, agent, target.ID)
		if err != nil {
			return err
		}
		if taken {
			return errAnswerTaken
		}
		return nil
	}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
			}
		}
		_, err = h.deleteComment(ctx, answer.ID, issue.WorkspaceID, taken)
		if err == nil || errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if errors.Is(err, errAnswerTaken) {
			return err
		}
	}
	return err
}

// announceReopenedQuestion tells clients a question is open again after its
// answer was deleted, and brings back its reminder. The reopen itself was
// committed with the delete; this is the notification side.
func (h *Handler) announceReopenedQuestion(r *http.Request, question db.Comment, actorType, actorID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), questionFollowUpTimeout)
	defer cancel()
	workspaceID := uuidToString(question.WorkspaceID)
	h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, map[string]any{
		"comment": h.questionCommentResponse(r.WithContext(ctx), question),
	})
	rows, err := h.Queries.UnarchiveInboxByIssueTypeAndComment(ctx, db.UnarchiveInboxByIssueTypeAndCommentParams{
		WorkspaceID: question.WorkspaceID,
		IssueID:     question.IssueID,
		Type:        "agent_question",
		CommentID:   uuidToString(question.ID),
	})
	if err != nil {
		slog.Warn("restore question reminder failed", "comment_id", uuidToString(question.ID), "error", err)
		return
	}
	for _, row := range rows {
		if row.RecipientType != "member" {
			continue
		}
		h.publish(protocol.EventInboxUnarchived, workspaceID, "member", uuidToString(row.RecipientID), map[string]any{
			"item_id":      uuidToString(row.ID),
			"issue_id":     uuidToString(question.IssueID),
			"recipient_id": uuidToString(row.RecipientID),
		})
	}
}

func (h *Handler) questionCommentResponse(r *http.Request, c db.Comment) CommentResponse {
	cid := uuidToString(c.ID)
	reactions := h.groupReactions(r, []pgtype.UUID{c.ID})
	attachments := h.groupAttachments(r, []pgtype.UUID{c.ID})
	return commentToResponse(c, reactions[cid], attachments[cid])
}

// writeQuestionAlreadyAnswered answers 409 with the question as it stands, so
// a client that lost the race can show the accepted answer.
func (h *Handler) writeQuestionAlreadyAnswered(w http.ResponseWriter, r *http.Request, c db.Comment) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":    "this question has already been answered",
		"question": h.questionCommentResponse(r, c),
	})
}

// ListPendingQuestions shares a single workspace query across board cards.
// Return identifiers only and apply the same project and invocation policy as answer.
func (h *Handler) ListPendingQuestions(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUserID(w, r)
	if !ok {
		return
	}
	ws, ok := parseUUIDOrBadRequest(w, ctxWorkspaceID(r.Context()), "workspace id")
	if !ok {
		return
	}
	workspace := uuidToString(ws)
	if member, ok := ctxMember(r.Context()); ok && member.Role == "guest" {
		writeJSON(w, http.StatusOK, map[string][]string{})
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, workspace)
	if !ok {
		return
	}
	rows, err := h.DB.Query(r.Context(), `
 SELECT i.id,i.project_id,c.id::text AS target,c.author_id FROM comment c JOIN issue i ON i.id=c.issue_id AND i.workspace_id=c.workspace_id
 LEFT JOIN issue_question mapped ON mapped.workspace_id=c.workspace_id AND mapped.issue_id=c.issue_id AND mapped.comment_id=c.id
 WHERE c.workspace_id=$1 AND ((coalesce(mapped.kind,'agent')='agent') OR
 (mapped.kind='coordinator' AND mapped.actor_id=$2 AND EXISTS(SELECT FROM development_request a WHERE a.workspace_id=$1 AND a.issue_id=c.issue_id AND a.id=mapped.authorization_id AND a.revision=mapped.subject_revision AND a.demand_id IS NULL AND a.active)))
 AND coalesce(mapped.status,'open')='open' AND i.status NOT IN ('done','closed','cancelled') AND c.question IS NOT NULL AND c.question_answered_at IS NULL AND c.deleted_at IS NULL AND c.author_type='agent'
 UNION ALL
 SELECT i.id,i.project_id,CASE WHEN d.status='awaiting_user' AND d.state->>'question_id'<>''
   THEN d.state->>'question_id'
   ELSE concat('manual-',d.run_id,'-',coalesce(d.state#>>'{manual,round}','0'),'-',d.state#>>'{manual,stage}') END,NULL::uuid
 FROM demand_workspace d JOIN issue i ON i.id=d.issue_id AND i.workspace_id=d.workspace_id
 WHERE d.workspace_id=$1 AND d.actor_id=$2 AND i.status NOT IN ('done','closed','cancelled') AND d.state->'ui_session' IS NULL AND (d.status<>'deferred' OR d.state->>'authorization_id' IS NULL) AND (
 (NOT EXISTS(SELECT FROM issue_question q WHERE q.workspace_id=$1 AND q.demand_id=d.id AND q.question_id=d.state->>'question_id' AND q.delivery<>'sent') AND
   (d.status='awaiting_user' AND d.state->>'question_id'<>'')) OR
   (d.status IN ('awaiting_user','verifying','deferred') AND d.run_id IS NOT NULL
    AND d.state#>>'{manual,recorded}' IS DISTINCT FROM 'true' AND d.state#>>'{manual,stage}' IN ('choice','environment','paused','path','report','deferred'))
 )
 UNION SELECT i.id,i.project_id,q.question_id,NULL::uuid FROM issue_question q
 JOIN issue i ON i.id=q.issue_id AND i.workspace_id=q.workspace_id
 WHERE q.workspace_id=$1 AND q.actor_id=$2 AND EXISTS(SELECT FROM comment c WHERE c.workspace_id=$1 AND c.issue_id=q.issue_id AND c.id=q.comment_id AND c.deleted_at IS NULL)
 AND (q.kind IN ('blocked','ui') AND EXISTS(SELECT FROM demand_workspace d WHERE d.workspace_id=$1 AND d.issue_id=q.issue_id AND d.id=q.demand_id AND d.run_id=q.run_id AND d.revision=q.subject_revision AND d.project_id=i.project_id AND d.actor_id=$2)
 OR q.kind='binding' AND EXISTS(SELECT FROM development_request a WHERE a.workspace_id=$1 AND a.issue_id=q.issue_id AND a.id=q.authorization_id AND a.active AND a.revision=q.subject_revision AND a.demand_id IS NULL)) AND q.status='open' AND q.delivery='sent' AND i.status NOT IN ('done','closed','cancelled')
 ORDER BY target
 `, ws, parseUUID(user))
	if err != nil {
		writeError(w, 500, "cannot load questions")
		return
	}
	type item struct {
		Issue   pgtype.UUID
		Project pgtype.UUID
		ID      string
		Agent   pgtype.UUID
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		writeError(w, 500, "cannot read questions")
		return
	}
	result := map[string][]string{}
	for _, v := range items {
		if !hidden.CanSeeProject(v.Project) {
			continue
		}
		prefix := "demand-question-"
		if v.Agent.Valid {
			a, e := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{ID: v.Agent, WorkspaceID: ws})
			if e != nil || a.ArchivedAt.Valid || !a.RuntimeID.Valid || !h.canInvokeAgent(r.Context(), a, "member", user, user, workspace) {
				continue
			}
			prefix = "comment-"
		}
		key := uuidToString(v.Issue)
		result[key] = append(result[key], prefix+v.ID)
	}
	writeJSON(w, http.StatusOK, result)
}

// An answered timestamp without an answer comment closes the ordinary question.
func (h *Handler) DismissCommentQuestion(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	commentUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "commentId"), "comment id")
	if !ok {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	question, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID:          commentUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil || question.DeletedAt.Valid {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	if !h.requireIssueIDVisible(w, r, workspaceID, question.IssueID, http.StatusNotFound, "comment not found") {
		return
	}
	issue, ok := h.loadIssueForUser(w, r, uuidToString(question.IssueID))
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if actorType != "member" {
		writeError(w, http.StatusForbidden, "only a member can dismiss a question")
		return
	}
	if question.Question == nil {
		writeError(w, http.StatusBadRequest, "comment is not a question")
		return
	}
	var ordinary bool
	if err := h.DB.QueryRow(r.Context(), `SELECT NOT EXISTS(SELECT FROM issue_question WHERE workspace_id=$1 AND issue_id=$2 AND comment_id=$3 AND kind<>'agent')`, wsUUID, issue.ID, question.ID).Scan(&ordinary); err != nil {
		writeError(w, 500, "cannot verify question")
		return
	}
	if !ordinary {
		writeError(w, 403, "not an ordinary question")
		return
	}
	if question.QuestionAnsweredAt.Valid {
		h.writeQuestionAlreadyAnswered(w, r, question)
		return
	}
	// Dismissing cannot be undone, so while the agent's record exists the
	// caller needs the same invoke permission an answer needs, even when the
	// agent is archived: archiving can be undone, and a member who could not
	// have answered must not close the question for its owner. Only a deleted
	// agent opens it to any member who can see the issue.
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          question.AuthorID,
		WorkspaceID: issue.WorkspaceID,
	})
	switch {
	case err == nil:
		if question.AuthorType == "agent" {
			originatorUserID := h.invokeOriginatorFromRequest(r, actorType, actorID)
			if !h.canInvokeAgent(r.Context(), agent, actorType, actorID, originatorUserID, workspaceID) {
				h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
				return
			}
		}
	case !errors.Is(err, pgx.ErrNoRows):
		slog.Warn("dismiss question: load asking agent failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to dismiss question")
		return
	}

	type written struct {
		question   db.Comment
		recipients []pgtype.UUID
	}
	result, err := wakeupWrite(h, r, func(q *db.Queries) (written, error) {
		dismissed, err := q.MarkCommentQuestionAnswered(r.Context(), db.MarkCommentQuestionAnsweredParams{
			ID:          question.ID,
			WorkspaceID: question.WorkspaceID,
		})
		if err != nil {
			return written{}, err
		}
		recipients, err := q.FollowUpDismissedQuestion(r.Context(), db.FollowUpDismissedQuestionParams{
			WorkspaceID: dismissed.WorkspaceID,
			IssueID:     dismissed.IssueID,
			DismissedBy: parseUUID(actorID),
			CommentID:   uuidToString(dismissed.ID),
		})
		if err != nil {
			return written{}, err
		}
		return written{question: dismissed, recipients: recipients}, nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Answered, dismissed or deleted between the read above and this write.
		current, getErr := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
			ID:          question.ID,
			WorkspaceID: question.WorkspaceID,
		})
		if getErr != nil || current.DeletedAt.Valid {
			writeError(w, http.StatusNotFound, "comment not found")
			return
		}
		h.writeQuestionAlreadyAnswered(w, r, current)
		return
	}
	if err != nil {
		slog.Warn("dismiss question failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to dismiss question")
		return
	}

	// The dismissal is committed; telling clients must finish even if the
	// client goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), questionFollowUpTimeout)
	defer cancel()
	resp := h.questionCommentResponse(r.WithContext(ctx), result.question)
	h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, map[string]any{"comment": resp})
	for _, recipient := range result.recipients {
		h.publishInboxRefreshForRecipient(r, workspaceID, uuidToString(recipient))
	}

	slog.Info("question dismissed", append(logger.RequestAttrs(r),
		"question_comment_id", uuidToString(question.ID),
		"issue_id", uuidToString(issue.ID),
	)...)
	writeJSON(w, http.StatusOK, resp)
}
