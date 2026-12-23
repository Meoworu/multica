package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *demandRecord) questionKey() string {
	return fmt.Sprintf("%s/%s/%d/%s", d.RunID.String(), d.Phase, d.Round, d.State.QuestionID)
}

// Called under the demand lock. A repeated delivery cannot replace the original prompt.
func (d *demandRecord) ensureCard(ctx context.Context, tx pgx.Tx, task pgtype.UUID) (db.IssueQuestion, error) {
	s := d.State
	actions := []string{"answer"}
	if d.Phase == "materials" {
		if s.Materials != nil && s.Materials.Question != nil {
			actions = s.Materials.Question.AvailableActions
		} else {
			actions = append(actions, "replace_tech_doc", "withdraw_tech_doc")
		}
	} else if s.Confirmation != nil && d.confirmationStage() {
		if s.Confirmation.Analysis != nil {
			actions = []string{"resolve_analysis"}
		} else {
			actions = append(actions, "feedback")
		}
	}
	snapshot := map[string]any{"question": s.Question, "confirmation": s.Confirmation, "materials": s.Materials}
	digest := manualHash([]any{snapshot, actions})
	key := d.questionKey()
	_, err := tx.Exec(ctx, `INSERT INTO issue_question(id,workspace_id,issue_id,source,ask_key,digest,actor_id,author_agent,source_task,demand_id,run_id,phase,round,question_id,kind,subject_id,subject_revision,step,snapshot,allowed_actions)
 VALUES($1,$2,$3,'direct',$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'demand',$9,$14,$11,$15,$16)
 ON CONFLICT(workspace_id,issue_id,source,ask_key) DO NOTHING`, dbid.NewV7(), d.WorkspaceID, d.IssueID, key, digest, d.ActorID, s.Agent, task, d.ID, d.RunID, d.Phase, d.Round, s.QuestionID, d.Revision+1, snapshot, actions)
	if err != nil {
		return db.IssueQuestion{}, err
	}
	q, err := db.New(tx).FindIssueQuestion(ctx, db.FindIssueQuestionParams{WorkspaceID: d.WorkspaceID, IssueID: d.IssueID, Source: "direct", AskKey: key})
	if err == nil && (q.Digest != digest || q.SourceTask != task || q.AuthorAgent != s.Agent || q.ActorID != d.ActorID) {
		return q, ErrDemandConflict
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE issue_question old SET successor_id=$3 FROM issue_question_reply r JOIN issue_question_execution e USING(workspace_id,issue_id,reply_id)
 WHERE old.workspace_id=$1 AND old.issue_id=$2 AND old.id=r.question_id AND r.workspace_id=$1 AND r.issue_id=$2 AND e.task_id=$4 AND old.id<>$3 AND old.successor_id IS NULL`, d.WorkspaceID, d.IssueID, q.ID, task)
	}
	return q, err
}

func (d *demandRecord) saveCardReply(ctx context.Context, tx pgx.Tx, q db.IssueQuestion, r DemandRequest, previous pgtype.UUID, secret bool) error {
	if q.ActorID != d.ActorID || q.DemandID != d.ID || q.RunID != d.RunID || q.QuestionID != r.QuestionID || !slices.Contains(q.AllowedActions, r.Choice) {
		return ErrDemandConflict
	}
	n, err := db.New(tx).AnswerIssueQuestion(ctx, db.AnswerIssueQuestionParams{WorkspaceID: d.WorkspaceID, IssueID: d.IssueID, ID: q.ID, ActorID: d.ActorID})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrDemandConflict
	}
	r.RequestID = ""
	digest := manualHash(r)
	if secret {
		r.Note = ""
	}
	_, err = tx.Exec(ctx, `INSERT INTO issue_question_reply(workspace_id,issue_id,question_id,reply_id,actor_id,digest,snapshot) VALUES($1,$2,$3,$4,$5,$6,$7)`, d.WorkspaceID, d.IssueID, q.ID, r.ReplyID, d.ActorID, digest, r)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO issue_question_execution(workspace_id,issue_id,reply_id,step,target_agent,expected_revision,predecessor) VALUES($1,$2,$3,$4,$5,$6,$7)`, d.WorkspaceID, d.IssueID, r.ReplyID, q.Step, d.State.Agent, d.Revision, previous)
	return err
}

func (s *TaskService) QuestionPage(ctx context.Context, p db.ListIssueQuestionsParams, actor pgtype.UUID) (protocol.QuestionPage, error) {
	page := protocol.QuestionPage{Items: []protocol.QuestionCard{}}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return page, err
	}
	defer tx.Rollback(ctx)
	if err = restoreConfirmationCard(ctx, tx, p.WorkspaceID, p.IssueID, actor); err != nil {
		return page, err
	}
	rows, err := db.New(tx).ListIssueQuestions(ctx, p)
	if err != nil {
		return page, err
	}
	var active []string
	err = tx.QueryRow(ctx, `SELECT ARRAY(SELECT q.id::text FROM issue_question q LEFT JOIN demand_workspace d ON d.workspace_id=q.workspace_id AND d.issue_id=q.issue_id AND d.id=q.demand_id AND d.run_id=q.run_id
 JOIN comment c ON c.id=q.comment_id AND c.workspace_id=q.workspace_id AND c.issue_id=q.issue_id AND c.deleted_at IS NULL
 JOIN issue i ON i.id=q.issue_id AND i.workspace_id=q.workspace_id
 WHERE q.workspace_id=$1 AND q.issue_id=$2 AND q.actor_id=$3 AND q.status='open' AND q.delivery='sent'
 AND i.status NOT IN ('done','closed','cancelled') AND (
 (q.source='agent' AND c.question_answered_at IS NULL AND c.question IS NOT NULL
 AND NOT EXISTS(SELECT FROM demand_workspace w WHERE w.workspace_id=i.workspace_id AND w.issue_id=i.id AND w.status NOT IN ('released','done'))
 AND ((q.kind='agent' AND i.creator_id=$3 AND i.creator_type='member') OR (q.kind='coordinator' AND EXISTS(SELECT FROM development_request a WHERE a.workspace_id=$1 AND a.issue_id=$2 AND a.actor_id=$3 AND a.id=q.authorization_id AND a.active AND a.revision=q.subject_revision AND a.run_id IS NULL)))) OR
 (d.actor_id=$3 AND i.project_id=d.project_id AND d.phase=q.phase AND (
 (q.source='direct' AND d.status='awaiting_user' AND d.state->>'question_id'=q.question_id) OR
 (q.source='step' AND d.revision=q.subject_revision AND d.status IN ('blocked','awaiting_user','verifying','deferred'))))
 OR (q.kind='binding' AND EXISTS(SELECT FROM development_request a WHERE a.workspace_id=$1 AND a.issue_id=$2 AND a.actor_id=$3 AND a.id=q.authorization_id AND a.active AND a.revision=q.subject_revision AND a.run_id IS NULL))))`, p.WorkspaceID, p.IssueID, actor).Scan(&active)
	if err != nil {
		return page, err
	}
	var closed bool
	if err = tx.QueryRow(ctx, `SELECT status IN ('done','closed','cancelled') FROM issue WHERE workspace_id=$1 AND id=$2`, p.WorkspaceID, p.IssueID).Scan(&closed); err != nil {
		return page, err
	}
	page.ActionableCount = len(active)
	if len(rows) > 100 {
		rows = rows[:100]
		page.Before = rows[99].IssueQuestion.ID.String()
	}
	for _, row := range rows {
		q := row.IssueQuestion
		card := protocol.QuestionCard{ID: q.ID.String(), Version: q.Version, SubjectRevision: q.SubjectRevision, Kind: q.Kind, CommentID: util.UUIDToString(q.CommentID), QuestionID: q.QuestionID, RunID: util.UUIDToString(q.RunID), Status: q.Status, Delivery: q.Delivery, AllowedActions: []string{}, RetryActions: []string{}, SuccessorID: util.UUIDToString(q.SuccessorID)}
		if closed && card.Status == "open" {
			card.Status = "closed"
		}
		if q.ActorID == actor {
			card.AuthorizationID = util.UUIDToString(q.AuthorizationID)
			card.Snapshot = json.RawMessage(q.Snapshot)
			if !closed && q.Source == "agent" && q.Delivery == "pending" && q.Status == "open" {
				card.Attempt = 1
				card.RetryActions = []string{"delivery"}
			}
			if !closed && q.Source == "direct" && q.Delivery == "pending" && q.Status == "open" {
				var attempts int
				err = tx.QueryRow(ctx, `SELECT attempts FROM confirmation_notice WHERE workspace_id=$1 AND issue_id=$2 AND demand_id=$3 AND run_id=$4 AND question_id=$5 AND due_at IS NOT NULL AND comment_id IS NULL`, q.WorkspaceID, q.IssueID, q.DemandID, q.RunID, q.SourceTask).Scan(&attempts)
				if err != nil && err != pgx.ErrNoRows {
					return page, err
				}
				if attempts > 0 {
					card.Attempt = attempts
					card.RetryActions = []string{"delivery"}
				}
			}
			if slices.Contains(active, card.ID) {
				card.CanAnswer = true
				card.AllowedActions = q.AllowedActions
			} else if card.Status == "open" && q.Delivery == "sent" {
				card.Status = "replaced"
			}
			if row.ReplyID.Valid {
				card.Reply = &protocol.QuestionReply{ID: row.ReplyID.String, Actor: actor.String(), Created: row.RepliedAt.Time.Format(time.RFC3339Nano), Snapshot: row.ReplySnapshot}
			}
			if row.ExecutionStatus.Valid {
				card.Execution = &protocol.QuestionExecution{Agent: row.TargetAgent.String(), Status: row.ExecutionStatus.String, Reason: row.Reason.String, Attempt: row.Attempt.Int32, Step: row.ExecutionStep.String}
				if !closed && row.ExecutionStatus.String == "failed" {
					card.RetryActions = []string{"execution"}
				}
			}
		}
		page.Items = append(page.Items, card)
	}
	return page, tx.Commit(ctx)
}
