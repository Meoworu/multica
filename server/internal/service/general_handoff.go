package service

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

func generalRows(phase string, old []generalEvidenceRow, items []protocol.GeneralItem) ([]generalEvidenceRow, bool) {
	if len(items) == 0 || phase != "product" && len(old) != len(items) {
		return nil, false
	}
	previous := map[string]string{}
	for _, v := range old {
		previous[v.ID] = v.Task
	}
	seen := map[string]bool{}
	var rows []generalEvidenceRow
	for _, v := range items {
		task, ok := previous[v.ID]
		if !safeDemandText(v.ID) || len(v.Task) > 0 && !safeDemandText(v.Task) || seen[v.ID] || phase != "product" && (!ok || !safeDemandText(v.Task)) {
			return nil, false
		}
		if phase == "develop" && (task != v.Task || v.Result != "pass" || !safeDemandText(v.Evidence)) {
			return nil, false
		}
		seen[v.ID] = true
		rows = append(rows, generalEvidenceRow{v.ID, v.Task, v.Result, redact.Text(v.Evidence)})
	}
	return rows, true
}

// The daemon posts evidence before completion. Keep it pending until the
// queue confirms the same execution succeeded, even across server restarts.
func (d *demandRecord) reportGeneral(ctx context.Context, tx pgx.Tx, r protocol.DemandReport, task pgtype.UUID) error {
	var old string
	err := tx.QueryRow(ctx, `SELECT result_digest FROM demand_step WHERE workspace_id=$1 AND demand_id=$2 AND task_id=$3 AND phase=$4 AND round=$5 AND attempt=$6`, d.WorkspaceID, d.ID, task, r.Phase, r.Round, r.Attempt).Scan(&old)
	if err == nil {
		if old == r.ResultDigest && r.Outcome == "completed" {
			return nil
		}
		return ErrDemandConflict
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if d.State.General.Cancelling || d.TaskID != task || d.Phase != r.Phase || d.Round != r.Round || d.Attempt != r.Attempt || d.Epoch != r.Epoch || d.State.General.ClaimRevision != r.Revision || d.State.General.Pending != nil || d.Status != "active" && d.Status != "verifying" {
		return ErrDemandConflict
	}
	var ev protocol.GeneralEvidence
	if !uniqueJSON(r.Evidence, &ev) || ev.DiffBytes < 0 || ev.DiffBytes > 512*1024 || (ev.DiffBytes == 0) != (ev.DiffDigest == "") || ev.DiffDigest != "" && (len(ev.DiffDigest) != 64 || !demandSHA.MatchString(ev.DiffDigest)) {
		return ErrDemandInvalid
	}
	g := d.State.General
	if r.Outcome == "failed" {
		reason := "general_failed"
		if demandRef.MatchString(r.Reason) {
			reason = r.Reason
		}
		if reason == "candidate_changed" {
			d.invalidateGeneral(ev.Docs)
		}
		d.blockGeneral(reason)
		d.TaskID = pgtype.UUID{}
	} else {
		if r.RunID != util.UUIDToString(d.RunID) || r.FeatureRel != d.FeatureRel || !demandSHA.MatchString(r.BaseSHA) || !demandSHA.MatchString(ev.Tree) || !demandSHA.MatchString(ev.Inputs) {
			return ErrDemandInvalid
		}
		if r.Outcome == "prepared" {
			if d.Phase != "product" || d.BaseSHA != "" && d.BaseSHA != r.BaseSHA || ev.DiffDigest != "" {
				return ErrDemandConflict
			}
			if d.BaseSHA != "" {
				if d.State.CandidateTree != ev.Tree || g.Inputs != ev.Inputs {
					return ErrDemandConflict
				}
				return nil
			}
			d.State.CandidateTree = ev.Tree
			g.Inputs = ev.Inputs
			g.Docs = ev.Docs
			_, err = tx.Exec(ctx, `UPDATE demand_workspace SET revision=revision+1,base_sha=$3,state=$4 WHERE workspace_id=$1 AND id=$2`, d.WorkspaceID, d.ID, r.BaseSHA, d.State)
			if err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		if r.Outcome != "completed" || d.BaseSHA != r.BaseSHA {
			return ErrDemandConflict
		}
		if ev.Question != "" && (!safeDemandText(ev.Question) || d.Phase == "review" || d.Phase == "confirm") {
			return ErrDemandInvalid
		}
		if d.Phase != "develop" && ev.Tree != d.State.CandidateTree {
			return ErrDemandConflict
		}
		if d.Phase == "recheck" && (ev.Question != "" || !d.validRecheck(ev)) {
			return ErrDemandConflict
		}
		if d.Phase == "confirm" && (ev.DecisionID == "" || ev.DecisionID != g.DecisionID || ev.Inputs != g.Inputs) {
			return ErrDemandConflict
		}
		if d.Phase == "review" && !d.validGeneralReview(ev) {
			return ErrDemandInvalid
		}
		ev.Summary = redact.Text(ev.Summary)

		ev.Risks = redact.Text(ev.Risks)
		ev.Unverified = redact.Text(ev.Unverified)
		ev.Report = redact.Text(ev.Report)
		for j := range ev.Items {
			ev.Items[j].Evidence = redact.Text(ev.Items[j].Evidence)
		}
		g.Pending = &ev
		_, err = tx.Exec(ctx, `INSERT INTO demand_step(workspace_id,demand_id,phase,round,attempt,task_id,role_key,result_digest,producer_id,evidence)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, d.WorkspaceID, d.ID, d.Phase, d.Round, d.Attempt, task, d.State.RoleKey, r.ResultDigest, d.DaemonID, ev)
		if err != nil {
			return err
		}
	}
	if err = d.save(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (d *demandRecord) validGeneralReview(ev protocol.GeneralEvidence) bool {
	r := ev.Review
	return ev.Isolated && r != nil && ev.Inputs == d.State.General.Inputs && r.SpecDigest == ev.Inputs && r.TaskID == util.UUIDToString(d.TaskID) && r.Tree == d.State.CandidateTree && r.Head == d.BaseSHA && r.Digest == resourceBlobDigest([]byte(ev.Report)) && (r.Verdict == "PASS" || r.Verdict == "BLOCKED") && strings.HasSuffix(ev.Report, "\nGATE: "+r.Verdict)
}

func (d *demandRecord) advanceGeneral(ctx context.Context, tx pgx.Tx, task pgtype.UUID, ev *protocol.GeneralEvidence) (*events.Event, error) {
	g := d.State.General
	d.State.Answer = ""
	d.State.QuestionID = ""
	d.State.Head = d.BaseSHA
	d.State.CandidateTree = ev.Tree
	g.Inputs = ev.Inputs
	g.Docs = ev.Docs
	if ev.Risks != "" || d.Phase == "develop" {
		g.Risks = redact.Text(ev.Risks)
	}
	if ev.Unverified != "" || d.Phase == "develop" {
		g.Unverified = redact.Text(ev.Unverified)
	}
	if ev.Summary != "" {
		g.Summary = ev.Summary
		g.History = append(g.History, generalHistory{d.Phase, ev.Summary})
	}
	if ev.Question != "" {
		if d.Phase != "product" {
			g.Feedback = ev.Question
			d.Round++
			d.generalNext("product")
			return nil, nil
		}
		return d.ask(ctx, tx, task, protocol.DirectEvidence{Question: ev.Question})
	}
	switch d.Phase {
	case "product", "planning", "develop":
		rows, ok := generalRows(d.Phase, g.Evidence, ev.Items)
		if !ok || ev.Summary == "" || d.Phase == "develop" && ev.DiffDigest == "" {
			if d.Phase != "product" && d.Attempt < 3 {
				g.Feedback = "Check every acceptance ID and task against the previous handoff. Correct omissions and repeat validation."
				d.Attempt++
				d.Status = "preparing"
			} else {
				d.blockGeneral("incomplete_evidence")
			}
			return nil, nil
		}
		g.Evidence = rows
		g.Feedback = ""
		d.generalNext(map[string]string{"product": "planning", "planning": "develop", "develop": "review"}[d.Phase])
	case "review":
		g.Review = ev.Report
		g.ReportDigest = ev.Review.Digest
		g.Verdict = ev.Review.Verdict
		d.State.Review = ev.Review
		if g.Verdict == "BLOCKED" {
			g.Feedback = ev.Report
			d.Round++
			d.State.Blocks++
			d.generalNext("develop")
			if d.State.Blocks >= 3 {
				d.blockGeneral("review_retry_limit")
			}
		} else {
			d.State.Blocks = 0
			if d.Status == "waiting_metrics" {
				d.generalNext("recheck")
			} else {
				d.awaitSelfTest()
			}
		}
	case "recheck":
		if !d.validRecheck(*ev) {
			return nil, ErrDemandConflict
		}
		d.awaitSelfTest()
	case "confirm":
		d.Status = "released"
		d.State.AcceptanceResult = "passed"
		g.Next = ""
		g.DecisionID = ""
	default:
		return nil, ErrDemandInvalid
	}
	return nil, nil
}
