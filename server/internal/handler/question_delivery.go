package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"net/http"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Reserve a validated envelope before attempting delivery. Until delivery,
// subject_id points at the target thread (the issue for top-level questions).
// The CLI token and credentials are never part of the envelope.
func (h *Handler) stageQuestion(ctx context.Context, p *db.SaveOrdinaryQuestionParams, parent, auth pgtype.UUID, revision int64) error {
	if !parent.Valid {
		parent = p.IssueID
	}
	if !auth.Valid {
		revision = 1
	}
	err := h.DB.QueryRow(ctx, `INSERT INTO issue_question AS q
 (id,workspace_id,issue_id,source,ask_key,digest,actor_id,author_agent,source_task,phase,round,question_id,kind,subject_id,subject_revision,step,snapshot,allowed_actions,authorization_id)
 VALUES($1,$2,$3,'agent',$4,$5,$6,$7,$8,'agent',1,$1::uuid::text,CASE WHEN $12::uuid IS NULL THEN 'agent' ELSE 'coordinator' END,$9,$10,'answer',$11,ARRAY['answer'],$12)
 ON CONFLICT(workspace_id,issue_id,source,ask_key) DO UPDATE SET digest=q.digest
 WHERE q.digest=excluded.digest AND q.actor_id=excluded.actor_id AND q.author_agent=excluded.author_agent
 AND q.authorization_id IS NOT DISTINCT FROM excluded.authorization_id AND q.subject_revision=excluded.subject_revision
 RETURNING id`, p.ID, p.WorkspaceID, p.IssueID, p.AskKey, p.Digest, p.ActorID, p.AuthorAgent, p.SourceTask, parent, revision, p.Snapshot, auth).Scan(&p.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return service.ErrDemandConflict
	}
	return err
}

func finishQuestionDelivery(ctx context.Context, tx pgx.Tx, id, comment pgtype.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE issue_question SET comment_id=$2,question_id=$2::uuid::text,subject_id=coalesce(authorization_id,$2),delivery='sent'
 WHERE id=$1 AND source='agent' AND delivery='pending' AND status='open' AND comment_id IS NULL`, id, comment)
	if err == nil && tag.RowsAffected() != 1 {
		return service.ErrDemandConflict
	}
	return err
}

// A new, member-authorized delivery transaction can only send the stored
// question. The original task is provenance, never an authentication token.
func (h *Handler) retryStagedQuestion(r *http.Request, i db.Issue, id, actor pgtype.UUID, input protocol.QuestionRetry) (bool, error) {
	if input.Step != "delivery" {
		return false, nil
	}
	ctx := r.Context()
	var key string
	err := h.DB.QueryRow(ctx, `SELECT ask_key FROM issue_question WHERE workspace_id=$1 AND issue_id=$2 AND id=$3 AND source='agent'`, i.WorkspaceID, i.ID, id).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	if input.Attempt != 1 || strings.TrimSpace(input.RequestID) == "" || len(input.RequestID) > 128 {
		return true, service.ErrDemandInvalid
	}
	q, err := h.Queries.FindIssueQuestion(ctx, db.FindIssueQuestionParams{WorkspaceID: i.WorkspaceID, IssueID: i.ID, Source: "agent", AskKey: key})
	if err != nil {
		return true, err
	}
	if q.ID != id || q.ActorID != actor {
		return true, service.ErrDemandForbidden
	}
	if q.Delivery == "sent" {
		return true, nil
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: q.AuthorAgent, WorkspaceID: i.WorkspaceID})
	if err != nil || agent.ArchivedAt.Valid || !agent.RuntimeID.Valid || !h.canInvokeAgent(ctx, agent, "member", actor.String(), actor.String(), i.WorkspaceID.String()) {
		return true, service.ErrDemandForbidden
	}
	var body agentquestion.Payload
	if json.Unmarshal(q.Snapshot, &body) != nil || q.Status != "open" || q.Delivery != "pending" {
		return true, service.ErrDemandConflict
	}
	parent := q.SubjectID
	if parent == i.ID {
		parent = pgtype.UUID{}
	}
	originalKey, ok := strings.CutPrefix(q.AskKey, q.SourceTask.String()+"/")
	if !ok || originalKey == "" {
		return true, service.ErrDemandConflict
	}
	receipt := newCommentReceipt(i, parent, "comment", "agent", agent.ID.String(), originalKey)
	tx, err := h.beginWakeupWrite(ctx)
	if err != nil {
		return true, err
	}
	defer tx.Rollback(ctx)
	queries := h.Queries.WithTx(tx)
	cid := dbid.NewV7()
	if err = receipt.claim(ctx, queries, cid); err != nil {
		if errors.Is(err, errCommentIdempotencyClaimed) {
			current, e := h.Queries.FindIssueQuestion(ctx, db.FindIssueQuestionParams{WorkspaceID: i.WorkspaceID, IssueID: i.ID, Source: "agent", AskKey: key})
			if e == nil && current.ID == id && current.Delivery == "sent" {
				return true, nil
			}
			return true, service.ErrDemandConflict
		}
		return true, err
	}
	var valid bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM issue i JOIN agent_task_queue t ON t.issue_id=i.id
 WHERE i.workspace_id=$1 AND i.id=$2 AND i.status NOT IN ('done','closed','cancelled') AND t.id=$3 AND t.agent_id=$4
 AND (t.status='running' OR t.completed_at IS NOT NULL)
 AND NOT EXISTS(SELECT FROM agent_task_queue n WHERE n.issue_id=i.id AND n.agent_id=t.agent_id AND n.created_at>t.created_at)
 AND NOT EXISTS(SELECT FROM demand_workspace d WHERE d.workspace_id=i.workspace_id AND d.issue_id=i.id AND d.status NOT IN ('released','done'))
 AND ($5::uuid IS NULL OR EXISTS(SELECT FROM comment c WHERE c.workspace_id=i.workspace_id AND c.issue_id=i.id AND c.id=$5 AND c.deleted_at IS NULL))
 AND (($6::uuid IS NULL AND i.creator_type='member' AND i.creator_id=$7)
 OR EXISTS(SELECT FROM development_request a JOIN squad s ON s.id=i.assignee_id AND s.workspace_id=a.workspace_id
 WHERE a.workspace_id=i.workspace_id AND a.issue_id=i.id AND a.id=$6 AND i.assignee_type='squad' AND a.revision=$8 AND a.active AND a.demand_id IS NULL AND s.leader_id=t.agent_id AND s.archived_at IS NULL))
 FOR UPDATE OF i)`, i.WorkspaceID, i.ID, q.SourceTask, q.AuthorAgent, parent, q.AuthorizationID, actor, q.SubjectRevision).Scan(&valid)
	if err != nil {
		return true, err
	}
	if !valid {
		return true, service.ErrDemandConflict
	}
	created, err := queries.CreateComment(ctx, db.CreateCommentParams{ID: cid, WorkspaceID: i.WorkspaceID, IssueID: i.ID, AuthorType: "agent", AuthorID: q.AuthorAgent, SourceTaskID: q.SourceTask, Type: "comment", ParentID: parent, Content: agentquestion.RenderQuestion(body), Question: q.Snapshot})
	if err != nil {
		return true, err
	}
	if err = finishQuestionDelivery(ctx, tx, id, cid); err != nil {
		return true, err
	}
	if err = tx.Commit(ctx); err != nil {
		return true, err
	}
	payload := map[string]any{"comment": commentToResponse(created.Comment(), nil, nil), "issue_title": i.Title, "issue_revision": created.IssueRevision}
	service.AddCommentIssueTouch(payload, created.IssueUpdatedAt, created.IssueLastActivityAt)
	h.publish(protocol.EventCommentCreated, i.WorkspaceID.String(), "agent", agent.ID.String(), payload)
	return true, nil
}

// StageTaskQuestions handles the private terminal queue after a network
// outage. A runtime can only record a missing envelope for its own task.
// This route cannot publish a comment or answer an existing question.
func (h *Handler) StageTaskQuestions(w http.ResponseWriter, r *http.Request) {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		writeError(w, 404, "unavailable")
		return
	}
	task, workspace, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var pending []protocol.QuestionEnvelope
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&pending) != nil || len(pending) > 32 {
		writeError(w, 400, "invalid question envelopes")
		return
	}
	if err := h.stageTaskEnvelopes(r, task, workspace, pending); err != nil {
		demandFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"synced": true})
}

func (h *Handler) stageTaskEnvelopes(r *http.Request, task db.AgentTaskQueue, workspace string, pending []protocol.QuestionEnvelope) error {
	ctx := r.Context()
	if task.Status != "running" || !task.IssueID.Valid {
		return service.ErrDemandConflict
	}
	i, err := h.Queries.GetIssue(ctx, task.IssueID)
	if err != nil {
		return err
	}
	if i.WorkspaceID.String() != workspace || i.CreatorType != "member" || !i.CreatorID.Valid || h.managedQuestionIssue(r, i) {
		return service.ErrDemandConflict
	}
	for _, q := range pending {
		if q.Task != task.ID.String() || q.Issue != i.ID.String() || strings.TrimSpace(q.Key) == "" || len(q.Key) > commentIdempotencyMaxKeyLength {
			continue
		}
		var parent pgtype.UUID
		if q.Parent != "" {
			parent = parseUUID(q.Parent)
			if !parent.Valid {
				continue
			}
			c, e := h.Queries.GetComment(ctx, parent)
			if errors.Is(e, pgx.ErrNoRows) {
				continue
			}
			if e != nil {
				return e
			}
			if c.WorkspaceID != i.WorkspaceID || c.IssueID != i.ID || c.DeletedAt.Valid {
				continue
			}
		}
		payload, e := agentquestion.Normalize(q.Payload)
		if e != nil || fieldlimit.CheckCommentContent(agentquestion.RenderQuestion(payload), "") != nil {
			continue
		}
		snapshot, _ := json.Marshal(payload)
		if strings.Contains(string(snapshot), `\u0000`) {
			continue
		}
		receipt := newCommentReceipt(i, parent, "comment", "agent", task.AgentID.String(), q.Key)
		if _, e := h.Queries.GetCommentIdempotencyReceipt(ctx, receipt.key); e == nil {
			continue
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		p := db.SaveOrdinaryQuestionParams{ID: dbid.NewV7(), WorkspaceID: i.WorkspaceID, IssueID: i.ID, ActorID: i.CreatorID, AuthorAgent: task.AgentID, SourceTask: task.ID, AskKey: task.ID.String() + "/" + q.Key, Snapshot: snapshot, Digest: fmt.Sprintf("%x", sha256.Sum256(append([]byte(uuidToString(parent)+"\n"), snapshot...)))}
		var auth pgtype.UUID
		var revision int64
		if task.IsLeaderTask {
			e = h.DB.QueryRow(ctx, `SELECT a.id,a.revision,a.actor_id FROM development_request a JOIN issue i ON i.id=a.issue_id AND i.workspace_id=a.workspace_id AND i.project_id=a.project_id
 JOIN squad s ON s.workspace_id=i.workspace_id AND s.id=i.assignee_id AND s.leader_id=$3 AND s.archived_at IS NULL
 WHERE a.workspace_id=$1 AND a.issue_id=$2 AND i.assignee_type='squad' AND i.assignee_id=$4 AND a.active AND a.demand_id IS NULL`, i.WorkspaceID, i.ID, task.AgentID, task.SquadID).Scan(&auth, &revision, &p.ActorID)
			if e != nil && !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}
		if e = h.stageQuestion(ctx, &p, parent, auth, revision); e != nil && !errors.Is(e, service.ErrDemandConflict) {
			return e
		}
	}
	return nil
}
