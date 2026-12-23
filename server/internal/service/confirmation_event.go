package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func confirmationVersion(v string) string {
	if len(v) == 0 || len(v) > 64 || strings.Trim(v, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ._-+") != "" {
		return "unknown"
	}
	return v
}

func (d *demandRecord) confirmationStage() bool {
	return d.WorkflowVersion == "direct" && d.State.ConfirmVersion == 1 && (d.Phase == "product" || d.Phase == "planning")
}

func (d *demandRecord) logConfirmation(ctx context.Context, tx pgx.Tx, key, digest, kind, before, result string) error {
	task := d.TaskID
	if kind == "daemon" {
		task = d.State.LastDirectTask
	}
	detail := map[string]any{"app_version": d.State.AppVersion, "daemon_version": d.State.DaemonVersion, "stage": d.Phase, "role": d.State.RoleKey, "run": d.RunID, "task": task, "question_id": d.State.QuestionID, "attempt": d.Attempt, "event": kind, "before": before, "after": d.Status, "result": result, "release": d.State.Release, "epoch": d.Epoch}
	_, e := tx.Exec(ctx, `INSERT INTO confirmation_event(workspace_id,issue_id,demand_id,event_key,digest,detail) VALUES($1,$2,$3,$4,$5,$6)`, d.WorkspaceID, d.IssueID, d.ID, key, digest, detail)
	return e
}

func (d *demandRecord) seenConfirmation(ctx context.Context, tx pgx.Tx, key, digest string) (bool, error) {
	var prev string
	e := tx.QueryRow(ctx, "SELECT digest FROM confirmation_event WHERE workspace_id=$1 AND demand_id=$2 AND event_key=$3", d.WorkspaceID, d.ID, key).Scan(&prev)
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if digest != prev {
		return false, ErrDemandConflict
	}
	return true, nil
}

func (d *demandRecord) acceptConfirmation(ev protocol.DirectEvidence) bool {
	r := ev.Confirmation
	if (r != nil && r.Questions != nil && !d.State.Interaction) || !r.Valid(d.Phase, ev.Question) || ev.Question != "" && !safeDemandText(ev.Question) {
		return false
	}
	s := &d.State
	if r.QuestionID != "" && (r.QuestionID != s.QuestionID || s.Answer == "" || s.Confirmation == nil || s.Confirmation.Analysis != nil) {
		return false
	}
	if r.Next == "product" && (s.Answer == "" || s.Confirmation == nil || s.Confirmation.Analysis != nil) {
		return false
	}
	if a := r.Analysis; a != nil {
		if !demandSHA.MatchString(a.ArtifactDigest) || (a.GateReason != "" && !safeDemandText(a.GateReason)) {
			return false
		}
		old := s.Confirmation
		same := old != nil && old.Analysis != nil && old.Analysis.ArtifactDigest == a.ArtifactDigest
		if same && (old.Analysis.FindingsDigest != a.FindingsDigest || old.Analysis.GatePassed != a.GatePassed) {
			return false
		}
		for _, f := range a.Findings {
			if !safeDemandText(f.ID) || !safeDemandText(f.Location) || !safeDemandText(f.Impact) || !safeDemandText(f.Suggestion) {
				return false
			}
			if r.Kind == "complete" && (!same || s.Decisions[f.ID] != "ignore") {
				return false
			}
		}
		if same && r.Kind == "ask" {
			return false
		}
	}
	if len(r.Questions) > 0 {
		if r.QuestionID != "" || !safeDemandText(agentquestion.RenderQuestion(agentquestion.Payload{Questions: r.Questions})) {
			return false
		}
	}
	s.Confirmation = r
	s.Decisions = nil
	s.Opinion = ""
	return true
}

func (d *demandRecord) resolveAnalysis(ctx context.Context, tx pgx.Tx, r DemandRequest) (bool, error) {
	s := &d.State
	if d.Phase != "planning" || s.Confirmation == nil || s.Confirmation.Analysis == nil {
		return false, ErrDemandConflict
	}
	a := s.Confirmation.Analysis
	if a.ArtifactDigest != r.ArtifactDigest || a.FindingsDigest != r.FindingsDigest {
		return false, ErrDemandConflict
	}
	if (r.Bulk != "") == (len(r.Decisions) > 0) {
		return false, ErrDemandInvalid
	}
	pending := map[string]string{}
	for _, f := range a.Findings {
		if s.Decisions[f.ID] == "" {
			pending[f.ID] = f.Impact
			if r.Bulk != "" {
				r.Decisions = append(r.Decisions, FindingDecision{f.ID, r.Bulk})
			}
		}
	}
	if len(r.Decisions) == 0 {
		return false, ErrDemandInvalid
	}
	for _, choice := range r.Decisions {
		if pending[choice.ID] == "" || (choice.Action != "fix" && choice.Action != "ignore") {
			return false, ErrDemandInvalid
		}
		delete(pending, choice.ID)
	}
	if !a.GatePassed && len(pending) == 0 {
		hasFix := false
		for _, f := range a.Findings {
			hasFix = hasFix || s.Decisions[f.ID] == "fix"
		}
		for _, choice := range r.Decisions {
			hasFix = hasFix || choice.Action == "fix"
		}
		if !hasFix {
			return false, ErrDemandInvalid
		}
	}
	if s.Decisions == nil {
		s.Decisions = map[string]string{}
	}
	for _, choice := range r.Decisions {
		var risk string
		for _, f := range a.Findings {
			if f.ID == choice.ID {
				risk = f.Impact
				break
			}
		}
		_, e := tx.Exec(ctx, `INSERT INTO confirmation_decision(workspace_id,issue_id,demand_id,run_id,question_id,version,finding_id,actor_id,action,risk) VALUES($1,$2,$3,$4,$5::text::uuid,$6,$7,$8,$9,$10)`, d.WorkspaceID, d.IssueID, d.ID, d.RunID, s.QuestionID, a.ArtifactDigest, choice.ID, d.ActorID, choice.Action, risk)
		if e != nil {
			return false, e
		}
		s.Decisions[choice.ID] = choice.Action
	}
	if len(pending) > 0 {
		return false, nil
	}
	d.Status = "preparing"
	s.Question = ""
	return true, nil
}

func (d *demandRecord) confirmationAction(ctx context.Context, tx pgx.Tx, op string, r DemandRequest) (bool, error) {
	s := &d.State
	if d.Status != "awaiting_user" || s.QuestionID == "" || s.QuestionID != r.QuestionID || r.RunID != util.UUIDToString(d.RunID) || s.Confirmation == nil {
		return false, ErrDemandConflict
	}
	if op == "cancel" {
		if d.ID.Valid {
			if _, err := tx.Exec(ctx, `UPDATE issue_question SET status='cancelled' WHERE workspace_id=$1 AND issue_id=$2 AND demand_id=$3 AND run_id=$4 AND question_id=$5 AND status='open'`, d.WorkspaceID, d.IssueID, d.ID, d.RunID, s.QuestionID); err != nil {
				return false, err
			}
		}
		d.Status = "released"
		s.AcceptanceResult = "cancelled"
		s.Question = ""
		s.Confirmation = nil
		return false, nil
	}
	switch r.Choice {
	case "resolve_analysis":
		return d.resolveAnalysis(ctx, tx, r)
	case "feedback":
		if r.Note != "" && !safeDemandText(r.Note) {
			return false, ErrDemandInvalid
		}
		s.Opinion = strings.TrimSpace(r.Note)
		return false, nil
	case "answer":
		if s.Confirmation.Analysis != nil {
			return false, ErrDemandConflict
		}
		if c := s.Confirmation; len(c.Questions) > 0 {
			if !s.Interaction || r.QuestionDigest != c.QuestionsDigest(s.Question) || r.QuestionDigest != c.QuestionDigest || r.Note != "" {
				return false, ErrDemandConflict
			}
			payload := agentquestion.Payload{Questions: c.Questions}
			normalized, err := agentquestion.NormalizeAnswers(payload, r.Answers)
			if err != nil {
				return false, ErrDemandInvalid
			}
			raw, _ := json.Marshal(normalized)
			r.Note = agentquestion.RenderAnswer(payload, normalized) + "\n" + string(raw)
		} else if r.QuestionDigest != "" || r.Answers != nil {
			return false, ErrDemandInvalid
		}
		return d.decide(d.ActorID, r)
	}
	return false, ErrDemandInvalid
}

func (d *demandRecord) finishWait(ctx context.Context, tx pgx.Tx) error {
	if d.State.WaitSince > 0 {
		d.State.WaitSeconds += max(0, time.Now().Unix()-d.State.WaitSince)
		d.State.WaitSince = 0
	}
	_, e := tx.Exec(ctx, "UPDATE confirmation_notice SET due_at=NULL WHERE demand_id=$1 AND workspace_id=$2 AND due_at IS NOT NULL", d.ID, d.WorkspaceID)
	return e
}

func terminalKey(r protocol.DemandReport) string {
	return fmt.Sprintf("receipt:%s:%d:%t", r.TaskID, r.Epoch, r.Outcome == "prepared")
}

func reportDigest(r protocol.DemandReport) string {
	// Transport versions may change on restart. ResultDigest already binds the evidence.
	r.AppVersion, r.DaemonVersion = "", ""
	r.Evidence = json.RawMessage("null")
	return manualHash(r)
}

func (d *demandRecord) checkConfirmationIssue(ctx context.Context, tx pgx.Tx) error {
	if !d.confirmationStage() && !(d.WorkflowVersion == "direct" && d.State.Interaction) {
		return nil
	}
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM issue WHERE workspace_id=$1 AND id=$2 FOR NO KEY UPDATE`, d.WorkspaceID, d.IssueID).Scan(&status); err != nil {
		return err
	}
	active, err := wakeupIssueActive(ctx, db.New(tx), db.Issue{Status: status, WorkspaceID: d.WorkspaceID})
	if err != nil {
		return err
	}
	if !active {
		return ErrDemandConflict
	}
	return nil
}

// The issue write already holds the issue lock. Never wait on the inverse
// lock order used by decisions and reminder delivery.
func CancelIssueConfirmation(ctx context.Context, tx pgx.Tx, i db.Issue, actor pgtype.UUID) error {
	if _, e := tx.Exec(ctx, `UPDATE development_request SET active=false,revision=revision+1,stage='released',reason='cancelled' WHERE workspace_id=$1 AND issue_id=$2 AND active AND run_id IS NULL AND binding ? 'run'`, i.WorkspaceID, i.ID); e != nil {
		return e
	}
	var d demandRecord
	err := tx.QueryRow(ctx, `SELECT to_jsonb(d) FROM demand_workspace d WHERE workspace_id=$1 AND issue_id=$2
 ORDER BY created_at DESC LIMIT 1 FOR NO KEY UPDATE NOWAIT`, i.WorkspaceID, i.ID).Scan(&d)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "55P03" {
		return ErrDemandConflict
	}
	if err != nil {
		return err
	}
	if !d.confirmationStage() || d.Status != "awaiting_user" {
		return nil
	}
	if actor != d.ActorID || i.ProjectID != d.ProjectID {
		return ErrDemandForbidden
	}
	member, err := db.New(tx).GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: i.WorkspaceID, UserID: actor})
	if err != nil || member.Role == "guest" {
		return ErrDemandForbidden
	}
	before := d.Status
	if _, err = d.confirmationAction(ctx, tx, "cancel", DemandRequest{RunID: util.UUIDToString(d.RunID), QuestionID: d.State.QuestionID}); err != nil {
		return err
	}
	if err = d.finishWait(ctx, tx); err != nil {
		return err
	}
	if err = d.logConfirmation(ctx, tx, "issue-cancel:"+d.State.QuestionID, "", "member", before, "cancel"); err != nil {
		return err
	}
	return d.save(ctx, tx)
}
