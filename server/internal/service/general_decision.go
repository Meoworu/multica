package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func (s *TaskService) changeGeneral(ctx context.Context, i db.Issue, actor pgtype.UUID, op string, r DemandRequest) (json.RawMessage, error) {
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "demand-"+util.UUIDToString(i.ID)); e != nil {
		return nil, e
	}
	digest := manualHash([]any{op, r})
	var prior string
	var view json.RawMessage
	e = tx.QueryRow(ctx, `SELECT digest,response FROM demand_request WHERE workspace_id=$1 AND issue_id=$2 AND actor_id=$3 AND request_id=$4`, i.WorkspaceID, i.ID, actor, r.RequestID).Scan(&prior, &view)
	if e == nil {
		if digest != prior {
			return nil, ErrDemandConflict
		}
		return view, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	var d *demandRecord
	if op != "start" {
		d, e = demandRead(ctx, tx, i.WorkspaceID, i.ID, true, true)
		if e != nil {
			return nil, e
		}
	}
	terminal, e := lockGeneralIssue(ctx, tx, i.WorkspaceID, i.ID)
	if e != nil {
		return nil, e
	}
	if terminal {
		return nil, ErrDemandConflict
	}
	i, e = db.New(tx).GetIssue(ctx, i.ID)
	if e != nil {
		return nil, e
	}
	if op == "start" {
		d, e = startGeneral(ctx, tx, i, actor, r)
	} else {
		if d.WorkflowVersion != generalVersion || d.ActorID != actor || d.ProjectID != i.ProjectID || d.State.Squad != assignedSquad(i) {
			return nil, ErrDemandForbidden
		}
		if d.Status == "released" || r.Revision != d.Revision || r.DemandID != util.UUIDToString(d.ID) {
			return nil, ErrDemandConflict
		}
		e = d.generalDecision(ctx, tx, op, r)
	}
	if e != nil {
		return nil, e
	}
	return s.saveGeneral(ctx, tx, i, d, func(view json.RawMessage) error {
		_, err := tx.Exec(ctx, `INSERT INTO demand_request(workspace_id,issue_id,actor_id,request_id,digest,response) VALUES($1,$2,$3,$4,$5,$6)`, i.WorkspaceID, i.ID, actor, r.RequestID, digest, view)
		return err
	})
}

func (d *demandRecord) generalDecision(ctx context.Context, tx pgx.Tx, op string, r DemandRequest) error {
	g := d.State.General
	if op == "cancel" {
		if d.TaskID.Valid {
			d.Epoch++
			g.Cancelling = true
			g.Pending = nil
			d.Status = "verifying"
		} else {
			d.releaseGeneral()
		}
		return nil
	}
	if d.TaskID.Valid {
		return ErrDemandConflict
	}
	if op == "resume" {
		if d.Status != "blocked" {
			return ErrDemandConflict
		}
		d.Attempt++
		d.BlockedReason = ""
		d.Status = "preparing"
		return nil
	}
	if op != "decision" {
		return ErrDemandInvalid
	}
	if d.Status != "awaiting_user" {
		return ErrDemandConflict
	}
	if r.RevisionKind != "" && r.Choice != "revise" {
		return ErrDemandInvalid
	}
	phase, round, tree, report := d.Phase, d.Round, d.State.CandidateTree, g.ReportDigest
	switch r.Choice {
	case "answer":
		if phase != "product" || d.State.QuestionID == "" || r.QuestionID != d.State.QuestionID {
			return ErrDemandConflict
		}
		if !safeDemandText(r.Note) {
			return ErrDemandInvalid
		}
		d.State.Answer = r.Note
		d.State.Question = ""
		d.Status = "preparing"
		d.Attempt++
	case "revise", "accept":
		if phase != "self_test" || g.Verdict != "PASS" || report == "" || d.State.Review == nil {
			return ErrDemandConflict
		}
		if r.Choice == "revise" {
			if !safeDemandText(r.Note) || (r.RevisionKind != "defect" && r.RevisionKind != "requirement") {
				return ErrDemandInvalid
			}
			g.Feedback = strings.TrimSpace(r.Note)
			g.RevisionKind = r.RevisionKind
			d.Round++
			if r.RevisionKind == "defect" {
				d.generalNext("develop")
			} else {
				d.generalNext("product")
			}
		} else {
			if r.ReportDigest != report || r.Round != round || r.CandidateTree != tree || r.RunID != util.UUIDToString(d.RunID) {
				return ErrDemandConflict
			}
			g.DecisionID = util.UUIDToString(dbid.NewV7())
			d.generalNext("confirm")
		}
	default:
		return ErrDemandInvalid
	}
	_, err := tx.Exec(ctx, `INSERT INTO demand_decision(workspace_id,demand_id,issue_id,run_id,phase,round,candidate_tree,report_digest,actor_id,choice,decided_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,clock_timestamp())`, d.WorkspaceID, d.ID, d.IssueID, d.RunID, phase, round, tree, report, d.ActorID, r.Choice)
	return err
}
