package service

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type manualSession struct {
	Recorded         bool                  `json:"recorded,omitempty"`
	AvailableActions []string              `json:"available_actions,omitempty"`
	DraftRevision    int                   `json:"draft_revision,omitempty"`
	Draft            []manualChoice        `json:"draft,omitempty"`
	SpecDigest       string                `json:"spec_digest,omitempty"`
	Summary          *manualSummary        `json:"summary,omitempty"`
	Stage            string                `json:"stage,omitempty"`
	Paths            []protocol.ManualPath `json:"paths,omitempty"`
	Pending          []string              `json:"pending,omitempty"`
	Round            int                   `json:"round,omitempty"`
	Digest           string                `json:"digest,omitempty"`
	ReportDigest     string                `json:"report_digest,omitempty"`
	Service          bool                  `json:"service,omitempty"`
	Repairing        bool                  `json:"repairing,omitempty"`
	Feedback         string                `json:"feedback,omitempty"`
	Reason           string                `json:"reason,omitempty"`
}

func manualHash(v any) string { b, _ := json.Marshal(v); return resourceBlobDigest(b) }
func (d *demandRecord) replay(ctx context.Context, tx pgx.Tx, r DemandRequest) (json.RawMessage, error) {
	if r.ReplyID == "" || len(r.ReplyID) > 128 || r.DemandID != util.UUIDToString(d.ID) || r.RunID != util.UUIDToString(d.RunID) {
		return nil, ErrDemandInvalid
	}
	old, err := db.New(tx).ManualReplyDigest(ctx, db.ManualReplyDigestParams{WorkspaceID: d.WorkspaceID, IssueID: d.IssueID, RunID: d.RunID, ReplyID: r.ReplyID, ActorID: d.ActorID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.RequestID = ""
	if manualHash(r) != old {
		return nil, ErrDemandConflict
	}
	var receipt json.RawMessage
	err = tx.QueryRow(ctx, `SELECT payload->'receipt' FROM manual_acceptance_event WHERE workspace_id=$1 AND issue_id=$2 AND run_id=$3 AND reply_id=$4 AND actor_id=$5`, d.WorkspaceID, d.IssueID, d.RunID, r.ReplyID, d.ActorID).Scan(&receipt)
	return receipt, err
}

func (d *demandRecord) recordReply(ctx context.Context, tx pgx.Tx, r DemandRequest) error {
	r.RequestID = ""
	receipt, err := d.view()
	if err != nil {
		return err
	}
	digest := manualHash(r)
	if d.State.FeishuQuestion {
		r.Note = ""
	}
	_, err = tx.Exec(ctx, `INSERT INTO manual_acceptance_event(workspace_id,issue_id,run_id,reply_id,actor_id,digest,payload) VALUES($1,$2,$3,$4,$5,$6,$7)`, d.WorkspaceID, d.IssueID, d.RunID, r.ReplyID, d.ActorID, digest, map[string]any{"request": r, "receipt": receipt})
	return err
}
func (d *demandRecord) seal(ctx context.Context, tx pgx.Tx) error {
	m := d.State.Manual
	if m == nil || m.Stage != "report" || m.ReportDigest != "" {
		return nil
	}
	m.Summary = manualTotals(m.Paths)
	report := struct {
		Manual                   *manualSession
		Head, Tree, Branch, Diff string
		Review                   *protocol.ReviewReceipt
	}{m, d.State.Head, d.State.CandidateTree, d.Branch, d.State.Diff, d.State.Review}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	m.ReportDigest = resourceBlobDigest(data)
	_, err = tx.Exec(ctx, `INSERT INTO manual_acceptance_round(workspace_id,issue_id,run_id,round,report,digest) VALUES($1,$2,$3,$4,$5,$6)`, d.WorkspaceID, d.IssueID, d.RunID, m.Round, data, m.ReportDigest)
	return err
}
func (d *demandRecord) projectStatus(ctx context.Context, tx pgx.Tx) error {
	status := ""
	switch d.Status {
	case "awaiting_user":
		status = "awaiting_confirmation"
	case "deferred":
		status = "pending_self_test"
	case "blocked":
		status = "blocked"
	case "released":
		if d.State.AcceptanceResult == "cancelled" {
			status = "cancelled"
		}
		if d.State.AcceptanceResult == "passed" {
			status = "done"
		}
	case "active", "delivering", "preparing", "verifying", "ready":
		status = "in_progress"
		if d.Phase == "review" && d.Status == "active" {
			status = "in_review"
		}
	}
	if d.WorkflowVersion == generalVersion {
		if d.Phase == "self_test" && d.Status == "awaiting_user" {
			status = "pending_self_test"
		}
		if d.Status == "released" && d.State.AcceptanceResult == "cancelled" {
			status = "cancelled"
		}
		if d.Status == "waiting_metrics" {
			status = "in_review"
		}
	}
	if status == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE issue SET status=$3,revision=revision+1,updated_at=now() WHERE workspace_id=$1 AND id=$2 AND status<>$3 AND status NOT IN ('cancelled','done')`, d.WorkspaceID, d.IssueID, status)
	return err
}
