package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Completion records describe the wait that ended this execution, not a failure.
func (s *TaskService) MaterialCompletionWait(ctx context.Context, ws, task pgtype.UUID) (*protocol.MaterialWait, error) {
	row, err := s.Queries.GetAgentTask(ctx, task)
	if err != nil {
		return nil, err
	}
	if !row.IssueID.Valid || s.TxStarter == nil {
		return nil, nil
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	d, err := demandRead(ctx, tx, ws, row.IssueID, true, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m := d.State.Materials
	if d.Status != "awaiting_user" || m == nil || m.Question == nil || m.Question.QuestionID != util.UUIDToString(task) {
		return nil, nil
	}
	if m.Wait != nil {
		return m.Wait, nil
	}
	q := m.Question
	return &protocol.MaterialWait{Reason: q.Kind, Message: q.Display, Actions: q.AvailableActions, TaskID: q.TaskID, QuestionID: q.QuestionID, Revision: q.SourceRevision}, nil
}
