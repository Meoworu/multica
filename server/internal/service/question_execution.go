package service

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"strings"
)

// The candidate read is advisory. Always lock the agent before the demand and intent.
func (s *TaskService) advanceQuestion(ctx context.Context, ws, issue pgtype.UUID, reply string) error {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var agent pgtype.UUID
	err = tx.QueryRow(ctx, `SELECT target_agent FROM issue_question_execution WHERE workspace_id=$1 AND issue_id=$2 AND reply_id=$3 AND status='waiting'`, ws, issue, reply).Scan(&agent)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	queries := db.New(tx)
	if _, err = queries.LockAgentForTaskEnqueue(ctx, agent); err != nil {
		return err
	}
	d, err := demandRead(ctx, tx, ws, issue, true, true)
	if err != nil {
		return err
	}
	var revision int64
	var predecessor, run, owner pgtype.UUID
	err = tx.QueryRow(ctx, `SELECT e.expected_revision,e.predecessor,q.run_id,q.actor_id FROM issue_question_execution e
 JOIN issue_question_reply r USING(workspace_id,issue_id,reply_id)
 JOIN issue_question q ON q.id=r.question_id AND q.workspace_id=r.workspace_id AND q.issue_id=r.issue_id
 WHERE e.workspace_id=$1 AND e.issue_id=$2 AND e.reply_id=$3 AND e.target_agent=$4 AND e.status='waiting' AND e.task_id IS NULL AND q.status='answered' FOR UPDATE OF e`, ws, issue, reply, agent).Scan(&revision, &predecessor, &run, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	finish := func(status, reason string, task pgtype.UUID) error {
		_, err := tx.Exec(ctx, `UPDATE issue_question_execution SET status=$4,reason=$5,task_id=$6,updated_at=now(),due_at=CASE WHEN $4='waiting' THEN now()+interval '3 seconds' END WHERE workspace_id=$1 AND issue_id=$2 AND reply_id=$3 AND status='waiting'`, ws, issue, reply, status, reason, task)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	i, err := queries.GetIssue(ctx, issue)
	if err != nil {
		return err
	}
	active, err := wakeupIssueActive(ctx, queries, i)
	if err != nil {
		return err
	}
	if !active || i.WorkspaceID != ws || d.ProjectID != i.ProjectID || d.ActorID != owner || d.RunID != run || d.Revision != revision || d.State.Agent != agent || d.Status == "released" || d.TaskID.Valid {
		return finish("cancelled", "conflict", pgtype.UUID{})
	}
	if predecessor.Valid {
		prev, err := queries.GetAgentTask(ctx, predecessor)
		if err != nil {
			return err
		}
		if !prev.CompletedAt.Valid || prev.IssueID != issue {
			return finish("waiting", "predecessor", pgtype.UUID{})
		}
	}
	if err = d.selectDirectRole(ctx, tx, d.State.RoleKey); err != nil || d.State.Agent != agent {
		return finish("waiting", "resource", pgtype.UUID{})
	}
	var online, resource bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM agent a JOIN agent_runtime ar ON ar.id=a.runtime_id AND ar.workspace_id=a.workspace_id WHERE a.workspace_id=$1 AND a.id=$2 AND ar.daemon_id=$3 AND ar.status='online'), EXISTS(SELECT FROM project_resource WHERE workspace_id=$1 AND id=$4 AND project_id=$5 AND resource_ref->>'daemon_id'=$3)`, ws, agent, d.DaemonID, d.ResourceID, d.ProjectID).Scan(&online, &resource)
	if err != nil {
		return err
	}
	if !resource {
		return finish("waiting", "resource", pgtype.UUID{})
	}
	if !online {
		return finish("waiting", "offline", pgtype.UUID{})
	}
	var task db.AgentTaskQueue
	err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		var e error
		task, e = s.queueDirect(ctx, sp, i, d)
		if e != nil {
			return e
		}
		d.TaskID = task.ID
		return d.save(ctx, sp)
	})
	if err != nil {
		return finish("waiting", "queue", pgtype.UUID{})
	}
	if err = finish("queued", "", task.ID); err != nil {
		return err
	}
	s.publishDeferredWorkflowHandoff(ctx, task)
	return nil
}

func (s *TaskService) scanQuestions(ctx context.Context, pool *pgxpool.Pool, prev pgtype.UUID) error {
	query := `SELECT workspace_id,issue_id,reply_id FROM issue_question_execution WHERE status='waiting' AND due_at<=now() ORDER BY due_at LIMIT 32`
	var args []any
	if prev.Valid {
		query = `SELECT workspace_id,issue_id,reply_id FROM issue_question_execution WHERE status='waiting' AND predecessor=$1 LIMIT 32`
		args = append(args, prev)
	}
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return err
	}
	type candidate struct {
		WS, Issue pgtype.UUID
		Reply     string
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		return err
	}
	var first error
	for _, item := range items {
		if err = s.advanceQuestion(ctx, item.WS, item.Issue, item.Reply); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (s *TaskService) RetryExecution(ctx context.Context, i db.Issue, id, actor pgtype.UUID, input protocol.QuestionRetry) error {
	if !actor.Valid {
		return ErrDemandForbidden
	}
	if (input.Step != "delivery" && (input.Step != "execution" || input.Attempt < 1)) || strings.TrimSpace(input.RequestID) == "" || len(input.RequestID) > 128 {
		return ErrDemandInvalid
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	ws := i.WorkspaceID
	d, err := demandRead(ctx, tx, ws, i.ID, true, true)
	if err != nil {
		return err
	}
	if d.ActorID != actor {
		return ErrDemandForbidden
	}
	q, err := db.New(tx).LockIssueQuestion(ctx, db.LockIssueQuestionParams{WorkspaceID: ws, IssueID: i.ID, ID: id})
	if err != nil {
		return err
	}
	if input.Step == "delivery" {
		if q.Source != "direct" || q.ActorID != actor || q.DemandID != d.ID || q.RunID != d.RunID || q.QuestionID != d.State.QuestionID || d.Status != "awaiting_user" || q.Status != "open" || q.Delivery != "pending" || d.ProjectID != i.ProjectID {
			return ErrDemandConflict
		}
		if err = d.checkConfirmationIssue(ctx, tx); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE confirmation_notice SET due_at=now() WHERE workspace_id=$1 AND issue_id=$2 AND demand_id=$3 AND run_id=$4 AND question_id=$5 AND due_at IS NOT NULL AND comment_id IS NULL AND attempts=$6 AND attempts>0`, ws, i.ID, d.ID, d.RunID, q.SourceTask, input.Attempt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrDemandConflict
		}
		return tx.Commit(ctx)
	}
	if q.RunID != d.RunID || q.ActorID != actor || q.Status != "answered" || d.Status != "blocked" || d.TaskID.Valid || d.Phase != q.Step || d.ProjectID != i.ProjectID {
		return ErrDemandConflict
	}
	var reply string
	err = tx.QueryRow(ctx, `UPDATE issue_question_execution e SET status='waiting',attempt=attempt+1,epoch=NULL,predecessor=task_id,task_id=NULL,reason='',expected_revision=$6+1,due_at=now(),updated_at=now()
 FROM issue_question_reply r WHERE e.workspace_id=$1 AND e.issue_id=$2 AND r.workspace_id=$1 AND r.issue_id=$2 AND r.question_id=$3 AND e.reply_id=r.reply_id AND e.step=$4 AND e.attempt=$5 AND e.expected_revision=$6 AND e.status='failed' AND e.task_id IS NOT NULL RETURNING e.reply_id`, ws, i.ID, id, q.Step, input.Attempt, d.Revision).Scan(&reply)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDemandConflict
	}
	if err != nil {
		return err
	}
	d.State.RecoverWrites = d.canRecoverWrites()
	d.Status = "preparing"
	d.BlockedReason = ""
	if err = d.save(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	_ = s.advanceQuestion(ctx, ws, i.ID, reply)
	return nil
}

// A missing receipt does not prove failure. Keep execution retry disabled
// until the outcome is verified through the demand recovery flow.
func (d *demandRecord) blockMissingReceipt(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `UPDATE issue_question_execution
 SET status='unverified',reason='missing_receipt',expected_revision=$5,updated_at=now(),due_at=NULL
 WHERE workspace_id=$1 AND issue_id=$2 AND task_id=$3
 AND ((status='queued' AND epoch IS NULL) OR (status='running' AND epoch=$4))`,
		d.WorkspaceID, d.IssueID, d.TaskID, d.Epoch, d.Revision+1)
	if err != nil {
		return err
	}
	d.blockDirect("missing_receipt")
	return nil
}
