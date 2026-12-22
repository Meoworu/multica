package service

import (
	"context"
	"time"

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
		err = d.reportDirect(ctx, s, tx, r, taskID)
		if err != nil && d.State.ConfirmVersion == 1 && (r.Phase == "product" || r.Phase == "planning") {
			// An aborted transaction cannot persist a diagnostic. Recheck the
			// committed lease before recording a nonterminal failure separately.
			recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_ = tx.Rollback(recovery)
			s.recordRejectedReceipt(recovery, ws, id, taskID, r)
		}
		return err
	}
	return ErrDemandForbidden
}

func (s *TaskService) recordRejectedReceipt(ctx context.Context, ws, id, task pgtype.UUID, r protocol.DemandReport) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	d, err := demandRead(ctx, tx, ws, id, false, true)
	if err != nil || !d.confirmationStage() || d.TaskID != task || d.Epoch != r.Epoch || d.State.ClaimRevision != r.Revision || util.UUIDToString(d.RunID) != r.RunID || d.Phase != r.Phase {
		return
	}
	digest := reportDigest(r)
	if seen, e := d.seenConfirmation(ctx, tx, terminalKey(r), digest); seen || e != nil {
		return
	}
	key := "rejected:" + terminalKey(r)
	if seen, e := d.seenConfirmation(ctx, tx, key, digest); seen || e != nil {
		return
	}
	if d.logConfirmation(ctx, tx, key, digest, "receipt", d.Status, "receipt_rejected") == nil {
		_ = tx.Commit(ctx)
	}
}
