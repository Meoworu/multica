package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func developmentTarget(input protocol.Development) (string, string, protocol.Development) {
	v, e := normalizeDevelopment(input)
	if e != nil || input.Branch != "" && strings.TrimSpace(input.Branch) != input.Branch {
		return "blocked", "invalid_development_input", input
	}
	return "pending", "", v
}

// Keep the raw input and reserved execution identity in the existing request.
// A run is attached only once the selected device has checked its repository.
func saveDevelopment(ctx context.Context, tx pgx.Tx, i db.Issue, actor pgtype.UUID, input protocol.Development, request, resource string) error {
	stage, reason, v := developmentTarget(input)
	var rid pgtype.UUID
	var ref json.RawMessage
	rows, err := tx.Query(ctx, `SELECT id,resource_ref FROM project_resource WHERE workspace_id=$1 AND project_id=$2 AND resource_type='local_directory' AND ($3::text='' OR id::text=$3)`, i.WorkspaceID, i.ProjectID, resource)
	if err != nil {
		return err
	}
	_, err = pgx.CollectExactlyOneRow(rows, func(r pgx.CollectableRow) (bool, error) { return true, r.Scan(&rid, &ref) })
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, pgx.ErrTooManyRows) {
		rid = pgtype.UUID{}
		ref = nil
		if reason == "" {
			stage, reason = "blocked", "resource_missing"
			if errors.Is(err, pgx.ErrTooManyRows) {
				reason = "resource_ambiguous"
			}
		}
	} else if err != nil {
		return err
	}
	id := dbid.NewV7()
	binding := map[string]any{"request_id": request, "input": input, "run": dbid.NewV7().String(), "resource": ref}
	_, err = tx.Exec(ctx, `INSERT INTO development_request(id,workspace_id,issue_id,project_id,actor_id,squad_id,pmo,branch,tech_doc_url,binding,resource_id,stage,reason)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, id, i.WorkspaceID, i.ID, i.ProjectID, actor, assignedSquad(i), v.PMO, v.Branch, v.TechDocURL, binding, rid, stage, reason)
	return err
}

func (s *TaskService) DevelopmentRuntime(ctx context.Context, i db.Issue) pgtype.UUID {
	var id pgtype.UUID
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return id
	}
	defer tx.Rollback(ctx)
	_ = tx.QueryRow(ctx, `SELECT r.id FROM development_request a JOIN agent_runtime r ON r.workspace_id=a.workspace_id AND r.daemon_id=a.binding->'resource'->>'daemon_id' WHERE a.workspace_id=$1 AND a.issue_id=$2 AND a.active AND a.stage IN ('pending','ready') ORDER BY (r.owner_id=a.actor_id) DESC,r.last_seen_at DESC LIMIT 1`, i.WorkspaceID, i.ID).Scan(&id)
	return id
}

func (s *TaskService) DevelopmentWaiting(ctx context.Context, i db.Issue) bool {
	if s == nil || s.TxStarter == nil || os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return false
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return true
	}
	defer tx.Rollback(ctx)
	var waiting bool
	e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM development_request WHERE workspace_id=$1 AND issue_id=$2 AND active AND binding ? 'run' AND run_id IS NULL)`, i.WorkspaceID, i.ID).Scan(&waiting)
	return e != nil || waiting
}

func (s *TaskService) ClaimDevelopment(ctx context.Context, rt db.AgentRuntime) (*protocol.DevelopmentPreparation, error) {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || !rt.DaemonID.Valid {
		return nil, nil
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	var cmd protocol.DevelopmentPreparation
	var actor, issue, rid, project pgtype.UUID
	var mode, path, stage string
	c := &cmd.Context
	e = tx.QueryRow(ctx, `SELECT a.id::text,a.actor_id,a.issue_id,a.project_id,p.id,p.resource_ref,a.pmo,a.branch,a.binding->>'run',coalesce(nullif(p.resource_ref->>'execution_mode',''),'in_place'),p.resource_ref->>'local_path',a.stage,coalesce(a.binding->>'previous_run','')
 FROM development_request a JOIN project_resource p ON p.id=a.resource_id AND p.workspace_id=a.workspace_id AND p.project_id=a.project_id AND p.resource_ref=a.binding->'resource'
 JOIN issue i ON i.workspace_id=a.workspace_id AND i.id=a.issue_id AND i.project_id=a.project_id
 WHERE a.workspace_id=$1 AND p.resource_ref->>'daemon_id'=$2 AND a.active AND a.binding ? 'run'
 AND (a.stage IN ('pending','document_wait') OR a.stage IN ('claiming','retry') AND (a.binding->>'until')::timestamptz<now() OR a.stage='ready' AND i.triage_state IS NULL AND i.status<>'backlog' AND i.assignee_type IN ('agent','squad') AND a.run_id IS NULL
 OR a.stage='assigned' AND i.assignee_type IN ('agent','squad') AND EXISTS (
 SELECT FROM agent_task_queue t WHERE t.issue_id=i.id AND t.id::text=a.binding->>'assigned_task'
 AND t.completed_at IS NOT NULL AND (i.assignee_type<>'agent' OR i.assignee_id<>t.agent_id)))
 AND NOT EXISTS(SELECT FROM agent_task_queue t WHERE t.issue_id=a.issue_id AND t.id::text=a.binding->>'wait_task' AND t.completed_at IS NULL)
 AND (a.actor_id=$3 OR $4='public' OR a.actor_id=ANY($5::uuid[]))
 ORDER BY a.stage='ready',a.id LIMIT 1 FOR UPDATE OF a SKIP LOCKED`, rt.WorkspaceID, rt.DaemonID, rt.OwnerID, rt.Visibility, rt.SharedWith).Scan(&cmd.ID, &actor, &issue, &project, &rid, &cmd.Resource, &c.PMO, &c.Branch, &c.RunID, &mode, &path, &stage, &c.PreviousWorkspace)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	q := db.New(tx)
	i, e := q.GetIssue(ctx, issue)
	if e != nil {
		return nil, e
	}
	active, e := wakeupIssueActive(ctx, q, i)
	if e != nil {
		return nil, e
	}
	member, e := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: rt.WorkspaceID, UserID: actor})
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	allowed := e == nil && member.Role != "guest" && RuntimeAllowsUser(rt, actor)
	if allowed {
		hidden, err := projectaccess.ForMember(ctx, q, member)
		if err != nil {
			return nil, err
		}
		allowed = hidden.CanSeeProject(project)
	}
	if !active || !allowed {
		_, e = tx.Exec(ctx, `UPDATE development_request SET active=$2,stage='blocked',reason='access_or_status_changed',revision=revision+1 WHERE id::text=$1`, cmd.ID, active)
		if e != nil {
			return nil, e
		}
		return nil, tx.Commit(ctx)
	}
	if stage == "assigned" {
		// An explicit reassignment takes effect only after the last task exits.
		if _, e = tx.Exec(ctx, `UPDATE development_request SET stage='ready',revision=revision+1,binding=binding-'assigned_task' WHERE id::text=$1`, cmd.ID); e != nil {
			return nil, e
		}
		if e = tx.Commit(ctx); e != nil {
			return nil, e
		}
		return nil, s.dispatchPrepared(ctx, i, actor, cmd.ID)
	}
	if stage == "document_wait" {
		tx.Rollback(ctx)
		return nil, s.resumeDocument(ctx, i, actor, cmd.ID)
	}
	if stage == "ready" {
		tx.Rollback(ctx)
		return nil, s.dispatchPrepared(ctx, i, actor, cmd.ID)
	}
	if mode == "in_place" {
		if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", rt.DaemonID.String+":"+path); e != nil {
			return nil, e
		}
		var busy bool
		e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM development_request WHERE id::text<>$1 AND binding->'resource'->>'daemon_id'=$2 AND binding->'resource'->>'local_path'=$3 AND coalesce(binding->'resource'->>'execution_mode','')<>'worktree' AND (
 EXISTS (SELECT FROM agent_task_queue t WHERE t.issue_id=development_request.issue_id AND t.completed_at IS NULL AND t.id::text IN (binding->>'assigned_task',binding->>'wait_task'))
 OR EXISTS(SELECT FROM demand_workspace w JOIN agent_task_queue t ON t.id=w.active_task_id
 WHERE w.id=development_request.demand_id AND w.workspace_id=development_request.workspace_id AND t.completed_at IS NULL)
 OR (active AND (stage IN ('claiming','ready') OR run_id IS NOT NULL OR binding->'result'->>'head'<>'')
 AND EXISTS(SELECT FROM project_resource p WHERE p.id=development_request.resource_id AND p.resource_ref=development_request.binding->'resource')
 AND EXISTS(SELECT FROM issue i LEFT JOIN issue_status st ON st.workspace_id=i.workspace_id AND st.key=i.status
 WHERE i.id=development_request.issue_id AND i.project_id=development_request.project_id AND i.status NOT IN ('done','cancelled','closed') AND coalesce(st.category,'') NOT IN ('done','closed'))))
 )`, cmd.ID, rt.DaemonID, path).Scan(&busy)
		if e != nil {
			return nil, e
		}
		if busy {
			_, e = tx.Exec(ctx, `UPDATE development_request SET reason='directory_busy',stage='retry',binding=binding||jsonb_build_object('until',now()+interval '15 seconds'),revision=revision+1 WHERE id::text=$1`, cmd.ID)
			if e != nil {
				return nil, e
			}
			return nil, tx.Commit(ctx)
		}
	}
	c.DemandID, c.DaemonID, c.ResourceID, c.WorkspaceKey, c.ExecutionMode, c.IssueID, c.ProjectID, c.WorkspaceID = cmd.ID, rt.DaemonID.String, rid.String(), c.RunID, mode, issue.String(), project.String(), rt.WorkspaceID.String()
	e = tx.QueryRow(ctx, `UPDATE development_request SET stage='claiming',reason='',binding=binding||jsonb_build_object('until',now()+interval '10 minutes','runtime',$2::text),revision=revision+1 WHERE id::text=$1 RETURNING revision`, cmd.ID, rt.ID.String()).Scan(&cmd.Revision)
	if e != nil {
		return nil, e
	}
	return &cmd, tx.Commit(ctx)
}

func (s *TaskService) ReportDevelopment(ctx context.Context, rt db.AgentRuntime, result protocol.PreparationResult) error {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return ErrDemandForbidden
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var issue, actor pgtype.UUID
	if result.Reason == "" && (!demandSHA.MatchString(result.Head) || result.Directory == "") {
		return ErrDemandInvalid
	}
	e = tx.QueryRow(ctx, `UPDATE development_request a SET stage=CASE WHEN $5='' THEN 'ready' WHEN $5 IN ('remote_unavailable','directory_busy') THEN 'retry' ELSE 'blocked' END,reason=$5,binding=binding||jsonb_build_object('result',$6::jsonb,'until',now()+interval '30 seconds'),revision=revision+1
 WHERE workspace_id=$1 AND id::text=$2 AND active AND stage='claiming' AND revision=$3 AND binding->>'runtime'=$4 AND (binding->>'until')::timestamptz>now() AND ($5<>'' OR branch=$7)
 AND EXISTS(SELECT FROM issue i WHERE i.workspace_id=a.workspace_id AND i.id=a.issue_id AND i.project_id=a.project_id)
 AND EXISTS(SELECT FROM project_resource p WHERE p.workspace_id=a.workspace_id AND p.id=a.resource_id AND p.resource_ref=a.binding->'resource')
 RETURNING issue_id,actor_id`, rt.WorkspaceID, result.ID, result.Revision, rt.ID.String(), result.Reason, result, result.Branch).Scan(&issue, &actor)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	i, e := db.New(tx).GetIssue(ctx, issue)
	if e != nil {
		return e
	}
	active, err := wakeupIssueActive(ctx, db.New(tx), i)
	if err != nil {
		return err
	}
	if !RuntimeAllowsUser(rt, actor) {
		return ErrDemandForbidden
	}
	if !active {
		if _, e = tx.Exec(ctx, `UPDATE development_request SET active=false,stage='released' WHERE workspace_id=$1 AND id::text=$2`, rt.WorkspaceID, result.ID); e != nil {
			return e
		}
		return tx.Commit(ctx)
	}
	if e = tx.Commit(ctx); e != nil || result.Reason != "" {
		return e
	}
	return s.dispatchPrepared(ctx, i, actor, result.ID)
}

func (s *TaskService) dispatchPrepared(ctx context.Context, i db.Issue, actor pgtype.UUID, id string) error {
	if i.TriageState.Valid || i.Status == "backlog" || !i.AssigneeID.Valid || i.AssigneeType.String != "agent" && i.AssigneeType.String != "squad" {
		return nil
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var v protocol.Development
	var resource string
	var revision int64
	var materials bool
	e = tx.QueryRow(ctx, `SELECT pmo,branch,coalesce(tech_doc_url,''),resource_id::text,revision,
 EXISTS (SELECT FROM resource_binding WHERE workspace_id=$1 AND object_id=$4 AND kind='agent' AND package_key='materials' AND NOT withdrawn)
 FROM development_request WHERE workspace_id=$1 AND issue_id=$2 AND id::text=$3 AND active AND stage='ready'`, i.WorkspaceID, i.ID, id, i.AssigneeID).Scan(&v.PMO, &v.Branch, &v.TechDocURL, &resource, &revision, &materials)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	tx.Rollback(ctx)
	if i.AssigneeType.String == "agent" && !materials {
		e = s.enqueuePreparedAgent(ctx, i, actor, id, revision)
	} else {
		_, e = s.ChangeDemand(ctx, i, actor, "start", DemandRequest{RequestID: id, AuthorizationID: id, ResourceID: resource, Entry: "direct", Development: &v, Interaction: true})
	}
	if e == nil {
		return nil
	}
	slog.WarnContext(ctx, "development dispatch failed", "issue_id", i.ID.String(), "error", e)
	// A failed admission must remain visible on the original issue. Do not
	// let an unavailable assignee monopolize the device's ready queue.
	write, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer write.Rollback(ctx)
	reason := "dispatch_unavailable"
	if errors.Is(e, ErrDemandForbidden) {
		reason = "assignee_unavailable"
	}
	if errors.Is(e, ErrDemandConflict) {
		reason = "development_target_conflict"
	}
	if _, err = write.Exec(ctx, `UPDATE development_request SET stage='blocked',reason=$3,revision=revision+1 WHERE workspace_id=$1 AND id::text=$2 AND active AND stage='ready' AND run_id IS NULL AND revision=$4
 AND EXISTS (SELECT FROM issue i WHERE i.id=development_request.issue_id AND i.workspace_id=$1
 AND i.assignee_id=$5 AND i.assignee_type=$6 AND i.project_id=development_request.project_id)`, i.WorkspaceID, id, reason, revision, i.AssigneeID, i.AssigneeType); err != nil {
		return err
	}
	return write.Commit(ctx)
}

// RequestDevelopment handles human actions only. A comment cannot enter here.
// Version checks are scoped to the displayed record, including a released run.
func (s *TaskService) RequestDevelopment(ctx context.Context, i db.Issue, actor pgtype.UUID, op string, r DemandRequest) (json.RawMessage, error) {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || !i.ProjectID.Valid || r.RequestID == "" || len(r.RequestID) > 128 {
		return nil, ErrDemandInvalid
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "demand-"+i.ID.String()); e != nil {
		return nil, e
	}
	var replay bool
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM development_request WHERE workspace_id=$1 AND issue_id=$2 AND binding->>'request_id'=$3)`, i.WorkspaceID, i.ID, r.RequestID).Scan(&replay); e != nil {
		return nil, e
	}
	view := func() (json.RawMessage, error) {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return s.GetDemand(ctx, i.WorkspaceID, i.ID, actor)
	}
	if replay {
		return view()
	}
	d, e := demandRead(ctx, tx, i.WorkspaceID, i.ID, true, true)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	if e != nil {
		d = nil
	}
	var pending pgtype.UUID
	var version int64
	var current protocol.Development
	var key, stage, boundResource string
	var resourceChanged bool
	e = tx.QueryRow(ctx, `SELECT id,revision,pmo,branch,coalesce(tech_doc_url,''),coalesce(binding->>'run',''),stage,coalesce(resource_id::text,''),resource_id IS NOT NULL AND NOT EXISTS(SELECT FROM project_resource p WHERE p.id=a.resource_id AND p.project_id=$3 AND p.resource_ref=a.binding->'resource') FROM development_request a WHERE workspace_id=$1 AND issue_id=$2 AND active AND run_id IS NULL FOR UPDATE`, i.WorkspaceID, i.ID, i.ProjectID).Scan(&pending, &version, &current.PMO, &current.Branch, &current.TechDocURL, &key, &stage, &boundResource, &resourceChanged)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	var wait pgtype.UUID
	if pending.Valid {
		if !resourceChanged && op == "start" && key != "" && stage != "blocked" {
			return view()
		}
		if op == "redevelop" || r.DemandID != "" && r.DemandID != pending.String() || r.Revision != 0 && r.Revision != version {
			return nil, ErrDemandConflict
		}
		if stage == "assigned" {
			var finished bool
			if err := tx.QueryRow(ctx, `SELECT t.id,t.completed_at IS NOT NULL FROM agent_task_queue t JOIN development_request a ON a.issue_id=t.issue_id AND a.binding->>'assigned_task'=t.id::text WHERE a.id=$1`, pending).Scan(&wait, &finished); err != nil {
				return nil, err
			}
			if finished {
				wait = pgtype.UUID{}
				stage = "blocked"
			} else if op == "resume" {
				return view()
			}
		}
		if !resourceChanged && stage == "blocked" && op == "resume" && key != "" {
			// Preserve the binding if the checkout succeeded but dispatch failed.
			tag, err := tx.Exec(ctx, `UPDATE development_request SET stage='ready',reason='',revision=revision+1,
 binding=(binding-'assigned_task')||jsonb_build_object('initiator',coalesce(binding->>'initiator',actor_id::text),'request_id',$5::text),actor_id=$4
 WHERE id=$1 AND workspace_id=$2 AND binding->'result'->>'head'<>'' AND binding->'result'->>'reason'='' AND revision=$3`, pending, i.WorkspaceID, version, actor, r.RequestID)
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() == 1 {
				return view()
			}
		}
		if r.Development == nil {
			r.Development = &current
		}
		if !resourceChanged && r.ResourceID == "" {
			r.ResourceID = boundResource
		}
		if op == "edit" && !resourceChanged && stage != "blocked" && key != "" && r.ResourceID == boundResource {
			_, reason, normalized := developmentTarget(*r.Development)
			if reason == "" && normalized.PMO == current.PMO && normalized.Branch == current.Branch {
				if normalized.TechDocURL == current.TechDocURL {
					return view()
				}
				// A document change has no effect on an unassigned checkout.
				// An in-flight checkout must instead be superseded to reject stale reports.
				if stage != "claiming" && stage != "assigned" {
					if _, e = tx.Exec(ctx, `UPDATE development_request SET tech_doc_url=$2, binding=binding||jsonb_build_object('input',$3::jsonb,'request_id',$4::text),revision=revision+1 WHERE id=$1`, pending, normalized.TechDocURL, r.Development, r.RequestID); e != nil {
						return nil, e
					}
					return view()
				}
			}
		}
		if !resourceChanged && op == "resume" && key != "" && stage != "blocked" {
			return view()
		}
	} else if d != nil {
		if d.ProjectID != i.ProjectID || d.WorkflowVersion != "direct" {
			return nil, ErrDemandForbidden
		}
		if op == "start" && d.Status != "released" {
			return view()
		}
		if r.DemandID != "" && r.DemandID != d.ID.String() || r.Revision != 0 && r.Revision != d.Revision {
			return nil, ErrDemandConflict
		}
		if op == "resume" {
			tx.Rollback(ctx)
			r.DemandID = d.ID.String()
			r.Revision = d.Revision
			return s.ChangeDemand(ctx, i, actor, op, r)
		}
		if op == "redevelop" && (r.DemandID == "" || r.Revision == 0) {
			return nil, ErrDemandConflict
		}
		if (op == "redevelop") != (d.Status == "released") {
			return nil, ErrDemandConflict
		}
		if op == "redevelop" {
			// A closed issue can still have a worker finishing its last write.
			err := tx.QueryRow(ctx, `SELECT t.id FROM development_request a JOIN agent_task_queue t ON t.issue_id=a.issue_id AND t.id::text=a.binding->>'wait_task'
 WHERE a.workspace_id=$1 AND a.demand_id=$2 AND t.completed_at IS NULL`, i.WorkspaceID, d.ID).Scan(&wait)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			// Reopen only the observed terminal issue. A concurrent cancellation wins.
			tag, err := tx.Exec(ctx, `UPDATE issue SET status='in_progress',revision=revision+1,updated_at=now() WHERE workspace_id=$1 AND id=$2 AND revision=$3 AND project_id=$4`, i.WorkspaceID, i.ID, i.Revision, i.ProjectID)
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() != 1 {
				return nil, ErrDemandConflict
			}
		}
		current = protocol.Development{PMO: d.PMO, Branch: d.Branch, TechDocURL: d.State.TechDocURL}
		if r.Development == nil {
			r.Development = &current
		}
		if op == "edit" {
			if _, reason, normalized := developmentTarget(*r.Development); reason == "" {
				r.Development = &normalized
			}
			if r.ResourceID == "" {
				r.ResourceID = d.ResourceID.String()
			}
			if *r.Development == current && (r.ResourceID == "" || r.ResourceID == d.ResourceID.String()) {
				return view()
			}
			if d.Status == "delivering" || d.Phase == "deliver" {
				return nil, ErrDemandConflict
			}
			if d.State.Materials != nil && r.ResourceID == d.ResourceID.String() && current.PMO == r.Development.PMO && current.Branch == r.Development.Branch {
				if !validTechnicalSource(r.Development.TechDocURL) {
					return nil, ErrDemandInvalid
				}
				return s.updateDocument(ctx, tx, i, d, actor, r)
			}
			wait = d.TaskID
			if !wait.Valid {
				wait = d.State.DocumentWriter
			}
			// Retire the old target immediately. The replacement waits for the writer
			// to stop before it can be claimed, even if its report arrives late.
			_, e = tx.Exec(ctx, `UPDATE demand_workspace SET status='released',active_task_id=NULL,revision=revision+1,updated_at=now(),blocked_reason='target_changed' WHERE workspace_id=$1 AND id=$2`, i.WorkspaceID, d.ID)
			if e != nil {
				return nil, e
			}
		}
	} else if op != "start" && op != "resume" {
		return nil, ErrDemandConflict
	}
	if r.Development == nil {
		return nil, ErrDemandInvalid
	}
	_, e = tx.Exec(ctx, `UPDATE development_request SET active=false,stage='released',revision=revision+1 WHERE workspace_id=$1 AND issue_id=$2 AND active`, i.WorkspaceID, i.ID)
	if e != nil {
		return nil, e
	}
	if e = saveDevelopment(ctx, tx, i, actor, *r.Development, r.RequestID, r.ResourceID); e != nil {
		return nil, e
	}
	if pending.Valid {
		_, e = tx.Exec(ctx, `UPDATE development_request a SET binding=a.binding||jsonb_strip_nulls(jsonb_build_object('wait_task',coalesce(old.binding->'assigned_task',old.binding->'wait_task'),'previous_run',CASE WHEN old.branch=a.branch AND old.resource_id=a.resource_id THEN coalesce(old.binding->'run',old.binding->'previous_run') END)) FROM development_request old WHERE a.workspace_id=$1 AND a.issue_id=$2 AND a.active AND old.id=$3`, i.WorkspaceID, i.ID, pending)
		if e != nil {
			return nil, e
		}
	}
	if !pending.Valid && d != nil && d.Branch == r.Development.Branch && d.RunID.Valid {
		_, e = tx.Exec(ctx, `UPDATE development_request SET binding=binding||jsonb_build_object('previous_run',$3::text) WHERE workspace_id=$1 AND issue_id=$2 AND active AND resource_id=$4`, i.WorkspaceID, i.ID, d.RunID.String(), d.ResourceID)
		if e != nil {
			return nil, e
		}
	}
	if wait.Valid {
		_, e = tx.Exec(ctx, `UPDATE development_request SET binding=binding||jsonb_build_object('wait_task',$3::text),reason='waiting_for_writer' WHERE workspace_id=$1 AND issue_id=$2 AND active`, i.WorkspaceID, i.ID, wait.String())
		if e != nil {
			return nil, e
		}
	}
	return view()
}
