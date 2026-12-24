package service

import (
	"context"
	"github.com/jackc/pgx/v5"
	"slices"
)

func (d *demandRecord) reportActions() []string {
	m := d.State.Manual
	if d.Status == "blocked" && d.State.Approval != nil {
		if d.BlockedReason == "commit_failed" {
			return []string{"retry_commit"}
		}
		return []string{"verify_commit"}
	}
	if d.Status != "awaiting_user" || m.ReportDigest == "" || m.Summary == nil {
		return nil
	}
	if m.Recorded {
		return []string{"resume_report"}
	}
	actions := []string{"record_only"}
	for _, choice := range []string{"repair", "retest", "accept_commit"} {
		if m.Summary.Disabled[choice] == "" {
			actions = append(actions, choice)
		}
	}
	return actions
}

func (d *demandRecord) checkReportDecision(ctx context.Context, tx pgx.Tx, r DemandRequest) error {
	m := d.State.Manual
	if r.ReplyID == "" || r.ReportDigest != m.ReportDigest || !slices.Contains(d.reportActions(), r.Choice) {
		return ErrDemandConflict
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM manual_acceptance_round WHERE workspace_id=$1 AND issue_id=$2 AND run_id=$3 AND round=$4 AND digest=$5)`, d.WorkspaceID, d.IssueID, d.RunID, m.Round, r.ReportDigest).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrDemandConflict
	}
	return nil
}
