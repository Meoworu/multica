package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
)

func (d *demandRecord) markAction(ctx context.Context, tx pgx.Tx, status string) error {
	a := d.State.Approval
	if a == nil || !d.RunID.Valid {
		return ErrDemandConflict
	}
	intent, err := json.Marshal(a)
	if err != nil {
		return err
	}
	target := resourceBlobDigest(intent)
	phase := fmt.Sprintf("deliver/%d", d.Round)
	for _, op := range []string{"commit", "merge_master", "push_feature", "beta_task_id"} {
		if op == "beta_task_id" && a.Acceptance != "manual" {
			continue
		}
		expected, external, receipt := "", "", ""
		if status == "verified" {
			r := d.State.Receipt
			if r == nil {
				return ErrDemandConflict
			}
			expected = r.PushedCommit
			if op == "commit" {
				expected = r.FeatureCommit
			}
			if op == "beta_task_id" {
				external = r.BetaTaskID
			}
			receipt = d.FeatureRel + "/runs/" + r.RunID + "/delivery-receipt.json"
		}
		tag, err := tx.Exec(ctx, `INSERT INTO demand_action(workspace_id,demand_id,run_id,phase_round,action,target_digest,intent,before_sha,expected_sha,external_task_id,receipt_path,status) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
  ON CONFLICT(workspace_id,run_id,phase_round,action,target_digest) DO UPDATE SET status=EXCLUDED.status,expected_sha=EXCLUDED.expected_sha,external_task_id=EXCLUDED.external_task_id,receipt_path=EXCLUDED.receipt_path
  WHERE demand_action.demand_id=EXCLUDED.demand_id AND demand_action.intent=EXCLUDED.intent AND demand_action.status<>'verified'`, d.WorkspaceID, d.ID, d.RunID, phase, op, target, intent, a.Head, expected, external, receipt, status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrDemandConflict
		}
	}
	return nil
}
