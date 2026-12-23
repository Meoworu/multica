package service

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// The subject revision is fixed on entry. Saving a draft does not enter a step.
func (d *demandRecord) postStep(ctx context.Context, tx pgx.Tx, kind, step, label string, actions []string) error {
	id, cid := dbid.NewV7(), dbid.NewV7()
	key := fmt.Sprintf("%s/%s/%d/%s/%d", kind, d.ID.String(), d.Round, step, d.Revision)
	question := id.String()
	if kind == "manual" {
		question = fmt.Sprintf("manual-%s-%d-%s", d.RunID.String(), d.State.Manual.Round, step)
	}
	tag, err := tx.Exec(ctx, `INSERT INTO issue_question(id,workspace_id,issue_id,source,ask_key,digest,actor_id,author_agent,source_task,demand_id,run_id,phase,round,question_id,kind,subject_id,subject_revision,step,snapshot,allowed_actions,comment_id,delivery,authorization_id)
 VALUES($1,$2,$3,'step',$4,$5,$6,$7,$8,CASE WHEN $10::uuid IS NULL THEN NULL ELSE $9::uuid END,$10,$11,$12,$13,$14,$9,$15,$16,$17,$18,$19,'sent',nullif($20::text,'')::uuid)
 ON CONFLICT(workspace_id,issue_id,source,ask_key) DO NOTHING`, id, d.WorkspaceID, d.IssueID, key, manualHash([]any{label, actions}), d.ActorID, d.State.Agent, d.State.LastDirectTask, d.ID, d.RunID, d.Phase, d.Round, question, kind, d.Revision, step, map[string]any{"question": label}, actions, cid, d.State.AuthorizationID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE issue_question SET status='replaced',successor_id=$3 WHERE workspace_id=$1 AND issue_id=$2 AND source='step' AND status='open' AND id<>$3`, d.WorkspaceID, d.IssueID, id)
	if err != nil {
		return err
	}
	copy := *d
	copy.State.QuestionID = question
	_, err = copy.postNotice(ctx, tx, d.State.LastDirectTask, cid, id)
	return err
}

func (d *demandRecord) syncStep(ctx context.Context, tx pgx.Tx) error {
	if !d.State.Agent.Valid || d.WorkflowVersion != "direct" {
		return nil
	}
	m := d.State.Manual
	if d.Status == "blocked" && d.Phase != "deliver" {
		// An answered card owns its failed execution. Keep its one CAS retry
		// instead of also offering a second generic resume action.
		var retryable bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM issue_question_execution e JOIN issue_question_reply r USING(workspace_id,issue_id,reply_id)
 JOIN issue_question q ON q.id=r.question_id AND q.workspace_id=r.workspace_id AND q.issue_id=r.issue_id
 WHERE e.workspace_id=$1 AND e.issue_id=$2 AND q.demand_id=$3 AND q.run_id=$4 AND e.expected_revision=$5 AND e.status='failed' AND e.step=$6)`,
			d.WorkspaceID, d.IssueID, d.ID, d.RunID, d.Revision, d.Phase).Scan(&retryable); err != nil {
			return err
		}
		if retryable {
			return nil
		}
		actions := []string{"resume"}
		if d.State.Interaction && d.State.ConfirmVersion == 1 && (d.Phase == "developer" || d.Phase == "senior") && d.State.OldRun == "" {
			actions = append(actions, "return_product")
		}
		return d.postStep(ctx, tx, "blocked", d.Phase, d.BlockedReason, actions)
	}
	if u := d.State.UI; u != nil && d.Status == "awaiting_user" && u.Prompt != nil {
		return d.postStep(ctx, tx, "ui", u.Prompt.Step, u.Prompt.Step, u.Prompt.Actions)
	}
	if m != nil && (d.Status == "awaiting_user" || d.Status == "verifying" || d.Status == "deferred" || d.Status == "blocked" && d.Phase == "deliver") {
		actions := map[string][]string{
			"choice": {"start_manual", "defer_self_test", "start_ui_test"}, "deferred": {"start_manual", "start_ui_test"},
			"environment": {"environment", "pause"}, "paused": {"environment", "pause"},
			"path": {"save_manual_draft", "submit_manual_batch", "pause"}, "report": {"repair", "retest", "retry_commit", "verify_commit", "accept_commit"},
		}
		if allowed := actions[m.Stage]; len(allowed) > 0 {
			return d.postStep(ctx, tx, "manual", m.Stage, m.Stage, allowed)
		}
	}
	_, err := tx.Exec(ctx, `UPDATE issue_question SET status='replaced' WHERE workspace_id=$1 AND issue_id=$2 AND source='step' AND status='open'`, d.WorkspaceID, d.IssueID)
	return err
}

// Step decisions use the manual receipt and never start a second execution.
func (d *demandRecord) saveStepReply(ctx context.Context, tx pgx.Tx, r DemandRequest) error {
	r.RequestID = ""
	snapshot := map[string]any{"choice": r.Choice, "selected": r.Selected, "paths": r.Paths, "final_action": r.FinalAction}
	_, err := tx.Exec(ctx, `WITH accepted AS (
 UPDATE issue_question SET status='answered' WHERE workspace_id=$1 AND issue_id=$2 AND demand_id=$3 AND run_id=$4 AND actor_id=$5 AND subject_revision=$6 AND source='step' AND status='open' AND delivery='sent' AND kind IN ('ui','manual') RETURNING id
) INSERT INTO issue_question_reply(workspace_id,issue_id,question_id,actor_id,reply_id,digest,snapshot)
 SELECT $1,$2,id,$5,$7,$8,$9 FROM accepted`, d.WorkspaceID, d.IssueID, d.ID, d.RunID, d.ActorID, r.Revision, r.ReplyID, manualHash(r), snapshot)
	return err
}
