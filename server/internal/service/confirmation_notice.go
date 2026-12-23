package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func confirmationReason(reason string) string {
	switch reason {
	case "platform_configuration_changed", "staged_changes", "unverified_business_changes", "local_edit_conflict", "branch_conflict", "member_failed", "question_missing", "question_invalid", "analysis_invalid", "result_invalid", "result_missing", "missing_receipt", "candidate_changed", "direct_report_failed":
		return reason
	}
	return "execution_failed"
}

func (s *TaskService) RunConfirmations(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case prev := <-s.questionWake:
			if err := s.scanQuestions(ctx, pool, prev); err != nil {
				slog.Warn("question wake failed")
			}
			continue
		case <-ticker.C:
			if err := s.scanQuestions(ctx, pool, pgtype.UUID{}); err != nil {
				slog.Warn("question scan failed")
			}
		}
		for i := 0; i < 32; i++ {
			err := s.sweepConfirmation(ctx, pool)
			if errors.Is(err, pgx.ErrNoRows) {
				break
			}
			if err != nil {
				slog.Warn("confirmation sweep failed")
				break
			}
		}
	}
}

func (s *TaskService) sweepConfirmation(ctx context.Context, pool TxStarter) error {
	return s.sweepConfirmationFor(ctx, pool, pgtype.UUID{})
}

func (s *TaskService) sweepConfirmationFor(ctx context.Context, pool TxStarter, workspace pgtype.UUID) error {
	tx, e := pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var ws, id pgtype.UUID
	e = tx.QueryRow(ctx, `SELECT d.workspace_id,d.id FROM demand_workspace d
 LEFT JOIN agent_task_queue t ON t.id=d.active_task_id
 WHERE ($1::uuid IS NULL OR d.workspace_id=$1) AND d.workflow_version='direct'
 AND ((d.state->>'confirm_version'='1' AND d.phase IN ('product','planning') AND t.completed_at<now()-interval '30 seconds') OR EXISTS(SELECT FROM confirmation_notice n WHERE n.workspace_id=d.workspace_id AND n.demand_id=d.id AND n.due_at<=now()))
 ORDER BY d.updated_at LIMIT 1 FOR NO KEY UPDATE OF d SKIP LOCKED`, workspace).Scan(&ws, &id)
	if e != nil {
		return e
	}
	d, e := demandRead(ctx, tx, ws, id, false, true)
	if e != nil {
		return e
	}
	if d.TaskID.Valid && d.confirmationStage() {
		var expired bool
		if e = tx.QueryRow(ctx, "SELECT completed_at IS NOT NULL AND completed_at<now()-interval '30 seconds' FROM agent_task_queue WHERE id=$1", d.TaskID).Scan(&expired); e != nil {
			return e
		}
		if expired {
			before := d.Status
			if e = d.blockMissingReceipt(ctx, tx); e != nil {
				return e
			}
			if e = d.logConfirmation(ctx, tx, "lost:"+util.UUIDToString(d.TaskID), "", "timeout", before, "missing_receipt"); e != nil {
				return e
			}
			d.TaskID = pgtype.UUID{}
			if e = d.save(ctx, tx); e != nil {
				return e
			}
			return tx.Commit(ctx)
		}
	}
	var q, cid pgtype.UUID
	var attempts int
	e = tx.QueryRow(ctx, "SELECT question_id,attempts,comment_id FROM confirmation_notice WHERE workspace_id=$1 AND demand_id=$2 AND due_at<=now() LIMIT 1 FOR UPDATE", ws, id).Scan(&q, &attempts, &cid)
	if e != nil {
		return e
	}
	activeErr := d.checkConfirmationIssue(ctx, tx)
	if activeErr != nil && !errors.Is(activeErr, ErrDemandConflict) && !errors.Is(activeErr, pgx.ErrNoRows) {
		return activeErr
	}
	if activeErr != nil || d.Status != "awaiting_user" || util.UUIDToString(q) != d.State.QuestionID {
		if e = d.finishWait(ctx, tx); e != nil {
			return e
		}
		return tx.Commit(ctx)
	}
	var event *events.Event
	if cid.Valid {
		queries := db.New(tx)
		comment, err := queries.GetComment(ctx, cid)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (comment.DeletedAt.Valid || comment.IssueID != d.IssueID || comment.WorkspaceID != ws || comment.SourceTaskID != q) {
			if err = d.finishWait(ctx, tx); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		if err != nil {
			return err
		}
		issue, err := queries.GetIssue(ctx, d.IssueID)
		if err != nil {
			return err
		}
		fields := commentEventFields(comment)
		fields["revision"] = comment.Revision
		payload := map[string]any{"comment": fields, "issue_title": issue.Title, "issue_status": issue.Status, "issue_revision": issue.Revision}
		AddCommentIssueTouch(payload, issue.UpdatedAt, issue.LastActivityAt)
		event = &events.Event{Type: protocol.EventCommentCreated, WorkspaceID: util.UUIDToString(ws), ActorType: comment.AuthorType, ActorID: util.UUIDToString(comment.AuthorID), Payload: payload}
	} else {
		cid = dbid.NewV7()
		err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			var postErr error
			event, postErr = d.postQuestion(ctx, sp, q, cid)
			return postErr
		})

		if err != nil {
			cid = pgtype.UUID{}

			event = nil
		}
	}
	result := "broadcast_pending"
	if event == nil {
		result = "retry"
	}
	_, e = tx.Exec(ctx, `UPDATE confirmation_notice SET comment_id=$4,attempts=attempts+1,due_at=now()+make_interval(secs=>least(300,5*(attempts+1))) WHERE workspace_id=$1 AND demand_id=$2 AND question_id=$3`, ws, id, q, cid)
	if e != nil {
		return e
	}
	if e = d.logConfirmation(ctx, tx, fmt.Sprintf("notify:%s:%d", util.UUIDToString(q), attempts), "", "notification", d.Status, result); e != nil {
		return e
	}
	if e = tx.Commit(ctx); e != nil || event == nil || s.Bus == nil || !s.Bus.TryPublish(*event) {
		return e
	}
	// Keep the retry deadline until the committed comment has been broadcast.
	ack, e := pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer ack.Rollback(ctx)
	tag, e := ack.Exec(ctx, `UPDATE confirmation_notice SET due_at=NULL WHERE workspace_id=$1 AND demand_id=$2 AND question_id=$3 AND comment_id=$4 AND attempts=$5 AND due_at IS NOT NULL`, ws, id, q, cid, attempts+1)
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 1 {
		if e = d.logConfirmation(ctx, ack, fmt.Sprintf("broadcast:%s:%d", util.UUIDToString(q), attempts), "", "notification", d.Status, "sent"); e != nil {
			return e
		}
	}
	return ack.Commit(ctx)
}
