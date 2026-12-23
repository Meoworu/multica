package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
)

type ConfirmationEntry struct {
	Seq    int64           `json:"seq"`
	At     time.Time       `json:"at"`
	Detail json.RawMessage `json:"detail"`
}

func (s *TaskService) ConfirmationHistory(ctx context.Context, ws, issue, viewer pgtype.UUID, admin bool, cursor int64, access, eventID string) ([]ConfirmationEntry, error) {
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	d, e := demandRead(ctx, tx, ws, issue, true, access != "")
	if e != nil {
		return nil, e
	}
	if d.WorkflowVersion != "direct" {
		return nil, ErrDemandForbidden
	}
	list := []ConfirmationEntry{}
	if access != "" {
		eventUUID, e := util.ParseUUID(eventID)
		if e != nil {
			return nil, ErrDemandInvalid
		}
		switch access {
		case "device_mismatch", "no_device", "load_failed":
		default:
			return nil, ErrDemandInvalid
		}
		prefix := "access:" + util.UUIDToString(viewer) + ":"
		var count, total int
		if e = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE starts_with(event_key,$3)),count(*) FROM confirmation_event
 WHERE workspace_id=$1 AND demand_id=$2 AND created_at>now()-interval '1 minute' AND detail->>'event'='access'`, ws, d.ID, prefix).Scan(&count, &total); e != nil {
			return nil, e
		}
		key := prefix + util.UUIDToString(eventUUID)
		if seen, err := d.seenConfirmation(ctx, tx, key, access); err != nil {
			return nil, err
		} else if seen || count >= 20 || total >= 200 {
			return list, nil
		}
		if e = d.logConfirmation(ctx, tx, key, access, "access", d.Status, access); e != nil {
			return nil, e
		}
		return list, tx.Commit(ctx)
	}
	if d.ActorID != viewer && !admin {
		return nil, ErrDemandForbidden
	}
	rows, e := tx.Query(ctx, "SELECT seq,created_at,detail FROM confirmation_event WHERE workspace_id=$1 AND issue_id=$2 AND ($3::bigint=0 OR seq<$3) AND ($4 OR demand_id IN (SELECT id FROM demand_workspace WHERE workspace_id=$1 AND issue_id=$2 AND actor_id=$5)) ORDER BY seq DESC LIMIT 50", ws, issue, cursor, admin, viewer)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var item ConfirmationEntry
		if e = rows.Scan(&item.Seq, &item.At, &item.Detail); e != nil {
			return nil, e
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (s *TaskService) ConfirmationManaged(ctx context.Context, ws, issue pgtype.UUID, reason string) (bool, error) {
	if s == nil || s.TxStarter == nil {
		return false, nil
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return false, e
	}
	defer tx.Rollback(ctx)

	d, e := demandRead(ctx, tx, ws, issue, true, false)
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if d.WorkflowVersion != "direct" || d.State.ConfirmVersion != 1 || d.Status == "released" || (d.Phase != "materials" && !d.confirmationStage()) {
		return false, nil
	}
	switch reason {
	case "status_denied", "dispatch_denied", "fallback_denied":
	default:
		return true, ErrDemandInvalid
	}
	key := fmt.Sprintf("guard:%d:%d:%s", d.Epoch, d.Revision, reason)
	if seen, err := d.seenConfirmation(ctx, tx, key, reason); seen || err != nil {
		return true, err
	}
	if err := d.logConfirmation(ctx, tx, key, reason, "guard", d.Status, reason); err != nil {
		return true, err
	}
	return true, tx.Commit(ctx)
}

// Old notices carry a server-issued comment id. Never infer a card from comment text.
func restoreConfirmationCard(ctx context.Context, tx pgx.Tx, ws, issue, viewer pgtype.UUID) error {
	if !viewer.Valid {
		return nil
	}
	var task, comment pgtype.UUID
	err := tx.QueryRow(ctx, `SELECT n.question_id,c.id FROM confirmation_notice n
 JOIN demand_workspace d ON d.workspace_id=n.workspace_id AND d.issue_id=n.issue_id AND d.id=n.demand_id AND d.run_id=n.run_id
 JOIN comment c ON c.workspace_id=n.workspace_id AND c.issue_id=n.issue_id AND c.id=n.comment_id AND c.source_task_id=n.question_id AND c.author_type='agent' AND c.deleted_at IS NULL
 JOIN agent_task_queue t ON t.id=n.question_id AND t.issue_id=n.issue_id AND t.agent_id=c.author_id
 JOIN agent a ON a.id=t.agent_id AND a.workspace_id=n.workspace_id
 WHERE n.workspace_id=$1 AND n.issue_id=$2 AND d.actor_id=$3 AND d.workflow_version='direct' AND d.status='awaiting_user'
 AND d.state->>'question_id'=n.question_id::text AND d.state->>'agent'=c.author_id::text AND d.phase IN ('product','planning')
 AND NOT EXISTS(SELECT FROM issue_question q WHERE q.workspace_id=$1 AND q.issue_id=$2 AND (q.comment_id=c.id OR q.demand_id=d.id AND q.question_id=n.question_id::text))
 LIMIT 1 FOR NO KEY UPDATE OF d SKIP LOCKED`, ws, issue, viewer).Scan(&task, &comment)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	d, err := demandRead(ctx, tx, ws, issue, true, false)
	if err != nil {
		return err
	}
	if !d.confirmationStage() || d.ActorID != viewer || d.State.QuestionID != task.String() {
		return nil
	}
	q, err := d.ensureCard(ctx, tx, task)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE issue_question SET delivery='sent',comment_id=$4,subject_revision=$5 WHERE workspace_id=$1 AND issue_id=$2 AND id=$3 AND comment_id IS NULL AND status='open'`, ws, issue, q.ID, comment, d.Revision)
	return err
}
