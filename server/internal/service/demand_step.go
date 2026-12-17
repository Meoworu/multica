package service

import (
	"context"
	"errors"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (s *TaskService) ClaimDemand(ctx context.Context, ws pgtype.UUID, task db.AgentTaskQueue, daemonID string) (*protocol.DemandContext, error) {
	if !task.IssueID.Valid || os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return nil, nil
	}
	if s.TxStarter == nil {
		return nil, ErrDemandForbidden
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	d, err := demandRead(ctx, tx, ws, task.IssueID, true, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if d.WorkflowVersion == "direct" {
		return d.claimDirect(ctx, tx, task, daemonID)
	}
	return nil, ErrDemandConflict
}
