package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (s *TaskService) ReportDemand(ctx context.Context, ws pgtype.UUID, daemonID string, r protocol.DemandReport) error {
	if s.TxStarter == nil {
		return ErrDemandForbidden
	}
	id, err := util.ParseUUID(r.DemandID)
	if err != nil {
		return ErrDemandInvalid
	}
	taskID, err := util.ParseUUID(r.TaskID)
	if err != nil {
		return ErrDemandInvalid
	}

	if r.ResultDigest != resourceBlobDigest(r.Evidence) {
		return ErrDemandInvalid
	}

	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	d, err := demandRead(ctx, tx, ws, id, false, true)
	if err != nil {
		return err
	}
	if daemonID == "" || d.DaemonID != daemonID {
		return ErrDemandForbidden
	}
	if d.WorkflowVersion == generalVersion {
		return d.reportGeneral(ctx, tx, r, taskID)
	}
	if d.WorkflowVersion == "direct" {
		return d.reportDirect(ctx, s, tx, r, taskID)
	}
	return ErrDemandForbidden
}
