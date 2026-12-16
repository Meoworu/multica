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
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Keep the complete versioned evidence, including step-specific measurements,
// in demand_step. Only the following fields drive the state machine.
type demandEvidence struct {
	ReconfirmedCommit string          `json:"reconfirmed_commit"`
	StartedAt         *time.Time      `json:"started_at"`
	CompletedAt       *time.Time      `json:"completed_at"`
	Worktree          string          `json:"worktree"`
	CandidateTree     string          `json:"candidate_tree"`
	Head              string          `json:"head"`
	ReportDigest      string          `json:"report_digest"`
	FinalDigest       string          `json:"final_digest"`
	PublishScope      string          `json:"publish_scope"`
	History           []demandHistory `json:"history"`
	ReviewResult      string          `json:"review_result"`
	AcceptanceResult  string          `json:"acceptance_result"`
	NeedsInput        bool            `json:"needs_input"`
	Receipt           *demandReceipt  `json:"receipt"`
	ManifestDigest    string          `json:"manifest_digest"`
	FileCount         int             `json:"file_count"`
}

type demandReceipt struct {
	Issue             string `json:"issue"`
	RunID             string `json:"runId"`
	Branch            string `json:"branch"`
	Remote            string `json:"remote"`
	ReportDigest      string `json:"reportDigest"`
	FinalDigest       string `json:"finalDigest"`
	FeatureCommit     string `json:"featureCommit"`
	MasterCommit      string `json:"masterCommit"`
	PushedCommit      string `json:"pushedCommit"`
	BusinessChanged   *bool  `json:"businessChanged"`
	LocalReview       string `json:"localReview,omitempty"`
	LocalAcceptance   string `json:"localAcceptance,omitempty"`
	ReconfirmedCommit string `json:"reconfirmedCommit,omitempty"`
	BetaCommit        string `json:"betaCommit,omitempty"`
	BetaTaskID        string `json:"betaTaskId,omitempty"`
}

func (d *demandRecord) verifyReceipt(r *demandReceipt) bool {
	a := d.State.Approval
	if r == nil || a == nil || r.BusinessChanged == nil || r.Issue != util.UUIDToString(d.IssueID) || r.RunID != util.UUIDToString(d.RunID) || r.Branch != d.Branch || r.Remote != d.Remote || r.ReportDigest != a.ReportDigest || r.FinalDigest != a.FinalDigest || !demandSHA.MatchString(r.FeatureCommit) || !demandSHA.MatchString(r.MasterCommit) || !demandSHA.MatchString(r.PushedCommit) {
		return false
	}
	if *r.BusinessChanged != (a.ReconfirmedCommit != "") {
		return false
	}
	if *r.BusinessChanged && (r.LocalReview != "passed" || r.LocalAcceptance != "passed" || r.ReconfirmedCommit != r.PushedCommit || a.ReconfirmedCommit != r.PushedCommit) {
		return false
	}
	switch a.Acceptance {
	case "manual":
		return r.BetaCommit == r.PushedCommit && r.BetaTaskID != ""
	case "automation":
		return r.BetaCommit == "" && r.BetaTaskID == ""
	}
	return false
}

func (d *demandRecord) matches(r protocol.DemandReport) bool {
	return d.State.Claimed && r.TaskID == util.UUIDToString(d.TaskID) && r.Epoch == d.Epoch && r.Revision == d.State.ClaimRevision && r.Phase == d.Phase && r.Round == d.Round && r.Attempt == d.Attempt
}

func (d *demandRecord) step(ctx context.Context, tx pgx.Tx, r protocol.DemandReport, e demandEvidence, fingerprint string) error {
	outcome := r.Outcome
	if outcome == "started" {
		outcome = "running"
	}
	if e.StartedAt != nil && e.CompletedAt != nil && e.StartedAt.After(*e.CompletedAt) {
		return ErrDemandInvalid
	}
	if len(r.Evidence) == 0 {
		r.Evidence = json.RawMessage("{}")
	}
	data, err := json.Marshal(struct {
		Version      int             `json:"version"`
		ReportDigest string          `json:"event_digest"`
		Reason       string          `json:"reason,omitempty"`
		Data         json.RawMessage `json:"data"`
	}{1, fingerprint, r.Reason, r.Evidence})
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO demand_step(workspace_id,demand_id,phase,round,attempt,task_id,role_key,previous_phase,result_digest,producer_id,started_at,completed_at,outcome,evidence) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
 ON CONFLICT(workspace_id,demand_id,phase,round,attempt) DO UPDATE SET
 started_at=COALESCE(demand_step.started_at,excluded.started_at),completed_at=excluded.completed_at,outcome=excluded.outcome,result_digest=excluded.result_digest,evidence=CASE WHEN excluded.outcome='running' THEN excluded.evidence
 ELSE excluded.evidence || jsonb_build_object('started_digest',demand_step.evidence->>'event_digest') END
 WHERE demand_step.task_id=excluded.task_id AND demand_step.outcome='running' AND (excluded.outcome<>'running' OR demand_step.evidence=excluded.evidence) AND (excluded.completed_at IS NULL OR demand_step.started_at IS NULL OR demand_step.started_at<=excluded.completed_at)`, d.WorkspaceID, d.ID, d.Phase, d.Round, d.Attempt, d.TaskID, d.State.RoleKey, d.State.Previous, r.ResultDigest, d.DaemonID, e.StartedAt, e.CompletedAt, outcome, data)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrDemandConflict
	}
	return err
}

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
	var e demandEvidence
	if r.ResultDigest != resourceBlobDigest(r.Evidence) || !uniqueJSON(r.Evidence, &e) {
		return ErrDemandInvalid
	}
	data, _ := json.Marshal(r)
	fingerprint := resourceBlobDigest(data)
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
	if !d.matches(r) {
		var stored string
		err = tx.QueryRow(ctx, `SELECT CASE WHEN $7='started' AND outcome<>'running' THEN evidence->>'started_digest' ELSE evidence->>'event_digest' END FROM demand_step WHERE workspace_id=$1 AND demand_id=$2 AND phase=$3 AND round=$4 AND attempt=$5 AND task_id=$6`, ws, id, r.Phase, r.Round, r.Attempt, taskID, r.Outcome).Scan(&stored)
		if err == nil && stored == fingerprint {
			return nil
		}
		return ErrDemandConflict
	}
	if r.Outcome == "heartbeat" {
		_, err = tx.Exec(ctx, `UPDATE demand_workspace SET heartbeat=now() WHERE workspace_id=$1 AND id=$2 AND lease_epoch=$3`, ws, id, d.Epoch)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	switch r.Outcome {
	case "started", "completed", "aborted", "failed", "skipped":
	default:
		return ErrDemandInvalid
	}
	if err = d.step(ctx, tx, r, e, fingerprint); err != nil {
		return err
	}
	if r.Outcome == "started" {
		return tx.Commit(ctx)
	}
	d.finishAttempt()
	priorPhase := d.Phase
	if err = d.register(r); err != nil {
		d.block("run_conflict")
	} else if d.Status == "cancelled_retained" {
		// Preserve the final evidence but never dispatch after cancellation.
	} else if priorPhase == "deliver" && r.Reason == "local_review_required" && demandSHA.MatchString(e.ReconfirmedCommit) && d.State.Approval != nil {
		if err = d.markAction(ctx, tx, "failed"); err != nil {
			return err
		}
		original := d.State.Approval
		d.invalidate()
		d.State.OriginalApproval = original
		d.State.ReconfirmedCommit = e.ReconfirmedCommit
		d.Round++
		d.advance("review", "active")
	} else if r.Outcome != "completed" {
		reason := r.Reason
		if reason == "" {
			reason = "step_" + r.Outcome
		}
		if reason == "candidate_changed" || reason == "publish_scope_changed" {
			d.invalidate()
			d.Round++
			d.advance("review", "active")
		}
		d.block(reason)
	} else {
		route, loadErr := loadDemandRoute(ctx, tx, d, d.Preview)
		if loadErr != nil {
			d.block("snapshot_unavailable")
		} else if priorPhase == "archive" && !d.archiveVerified(ctx, tx, e) {
			d.block("archive_failed")
		} else if err = d.complete(route.Flow, r, e); err != nil {
			d.block("evidence_invalid")
		}
	}
	if priorPhase == "deliver" && d.State.Approval != nil {
		status := "unknown"
		if d.Phase == "archive" {
			status = "verified"
		} else if r.Outcome == "failed" && r.Reason != "delivery_unknown" {
			status = "failed"
		}
		if err = d.markAction(ctx, tx, status); err != nil {
			return err
		}
	}
	var next db.AgentTaskQueue
	if d.runnable() {
		// Retain the completed step if the next agent is temporarily unavailable.
		err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			var dispatchErr error
			next, dispatchErr = s.dispatchDemand(ctx, sp, d, d.Preview)
			return dispatchErr
		})
		if err != nil {
			next = db.AgentTaskQueue{}
			d.finishAttempt()
			if errors.Is(err, ErrDemandForbidden) {
				d.block("access_denied")
			} else {
				d.block("dispatch_unavailable")
			}
		}
	}
	if err = d.save(ctx, tx); err != nil {
		return fmt.Errorf("save demand result: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if next.ID.Valid {
		s.publishDeferredWorkflowHandoff(ctx, next)
	}
	return nil
}
