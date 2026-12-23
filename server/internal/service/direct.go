package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var directPMO = regexp.MustCompile(`\b(?:FD|PT|TRAIN)-[0-9]+\b`)
var directBranch = regexp.MustCompile("(?i)(?:分支(?:号|名)?|\\bbranch)\\s*(?:[:：=]|为|是|\\s)\\s*[`\"]?([^\\s，。；、`\"]+)")
var directJSON = regexp.MustCompile(`"development"\s*:\s*(\{[^{}]*\})`)

func directInput(title, note string) (protocol.Development, error) {
	var v, empty protocol.Development
	for _, p := range directPMO.FindAllString(directBranch.ReplaceAllString(title, ""), -1) {
		if v.PMO != "" && p != v.PMO {
			return empty, ErrDemandInvalid
		}
		v.PMO = p
	}
	for _, m := range directBranch.FindAllStringSubmatch(title, -1) {
		if v.Branch != "" && v.Branch != m[1] {
			return empty, ErrDemandInvalid
		}
		v.Branch = m[1]
	}
	for _, m := range directJSON.FindAllStringSubmatch(note, -1) {
		var x protocol.Development
		if !uniqueJSON([]byte(m[1]), &x) || v.TechDocURL != "" && x.TechDocURL != "" && v.TechDocURL != x.TechDocURL || x.PMO == "" || v.PMO != "" && x.PMO != v.PMO || v.Branch != "" && x.Branch != "" && v.Branch != x.Branch {
			return empty, ErrDemandInvalid
		}
		v.PMO = x.PMO
		if x.TechDocURL != "" {
			v.TechDocURL = x.TechDocURL
		}
		if x.Branch != "" {
			v.Branch = x.Branch
		}
	}
	return normalizeDevelopment(v)
}
func normalizeDevelopment(v protocol.Development) (protocol.Development, error) {
	v.TechDocURL = strings.TrimSpace(v.TechDocURL)
	if !validTechnicalSource(v.TechDocURL) {
		return protocol.Development{}, ErrDemandInvalid
	}
	v.Branch = strings.TrimSpace(v.Branch)
	if v.Branch == "" {
		v.Branch = v.PMO
	}
	if !demandPMO.MatchString(v.PMO) || !validDemandRef(v.Branch) || strings.HasPrefix(v.Branch, "refs/") || strings.EqualFold(v.Branch, "main") || strings.EqualFold(v.Branch, "master") || strings.EqualFold(v.Branch, "HEAD") {
		return protocol.Development{}, ErrDemandInvalid
	}
	return v, nil
}

func assignedSquad(i db.Issue) pgtype.UUID {
	if i.AssigneeType.String == "squad" {
		return i.AssigneeID
	}
	return pgtype.UUID{}
}

// Only the explicit development action creates a branch binding.
func (s *TaskService) bindDirect(ctx context.Context, i db.Issue, p db.CreateAgentTaskParams, manual protocol.Development, resource string, auth pgtype.UUID) error {
	if !p.Workbench || s.TxStarter == nil || !i.ProjectID.Valid || p.IsLeaderTask.Bool {
		return nil
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var sub, rid pgtype.UUID
	var daemon, role, mode string
	rows, e := tx.Query(ctx, `SELECT b.subscription_id,pr.id,ar.daemon_id,b.package_key,coalesce(nullif(pr.resource_ref->>'execution_mode',''),'in_place') FROM resource_binding b
 JOIN agent_runtime ar ON ar.workspace_id=b.workspace_id AND ar.id=$3
 JOIN project_resource pr ON pr.workspace_id=b.workspace_id AND pr.project_id=$4 AND pr.resource_type='local_directory'
 AND pr.resource_ref->>'daemon_id'=ar.daemon_id AND coalesce(pr.resource_ref->>'execution_mode','') IN ('','in_place','worktree') AND ($6::text='' OR pr.id::text=$6)
 WHERE b.workspace_id=$1 AND b.kind='agent' AND b.object_id=$2 AND NOT b.withdrawn
 AND (($5::uuid IS NULL AND b.package_key='materials') OR EXISTS(SELECT FROM resource_binding w JOIN squad s ON s.id=w.object_id AND s.workspace_id=w.workspace_id AND s.archived_at IS NULL
 JOIN squad_member sm ON sm.squad_id=s.id AND sm.member_type='agent' AND sm.member_id=b.object_id
 WHERE w.workspace_id=b.workspace_id AND w.subscription_id=b.subscription_id AND w.kind='squad' AND w.package_key='gflight-international-frontend' AND NOT w.withdrawn
 AND ($5::uuid IS NULL OR w.object_id=$5)))`, i.WorkspaceID, p.AgentID, p.RuntimeID, i.ProjectID, assignedSquad(i), resource)
	if e != nil {
		return e
	}
	_, e = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (bool, error) { return true, row.Scan(&sub, &rid, &daemon, &role, &mode) })
	if errors.Is(e, pgx.ErrTooManyRows) {
		return ErrDemandConflict
	}
	if errors.Is(e, pgx.ErrNoRows) {
		return ErrDemandForbidden
	}
	if e != nil {
		return e
	}
	if resource != "" && resource != util.UUIDToString(rid) {
		return ErrDemandForbidden
	}
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "demand-"+util.UUIDToString(i.ID)); e != nil {
		return e
	}
	d, e := demandRead(ctx, tx, i.WorkspaceID, i.ID, true, true)
	if e == nil && d.Status != "released" {
		if d.State.AuthorizationID != "" && d.State.AuthorizationID != auth.String() || d.WorkflowVersion != "direct" || d.ProjectID != i.ProjectID || d.ResourceID != rid || d.SubscriptionID != sub {
			return ErrDemandConflict
		}
		if manual.PMO != d.PMO || manual.Branch != d.Branch || manual.TechDocURL != "" && manual.TechDocURL != d.State.TechDocURL {
			return ErrDemandConflict
		}
		return nil
	}
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	v, e := normalizeDevelopment(manual)
	if e != nil {
		return fmt.Errorf("%w: check PMO and branch", e)
	}
	actor := p.OriginatorUserID
	if !actor.Valid {
		actor = p.AccountableUserID
	}
	if !actor.Valid {
		return ErrDemandForbidden
	}
	var interaction bool
	if e = checkMaterialStart(ctx, tx, i.WorkspaceID, sub, p.RuntimeID, &interaction); e != nil {
		return e
	}
	run := dbid.NewV7()
	demandID := dbid.NewV7()
	var key, stage, actual string
	e = tx.QueryRow(ctx, `SELECT coalesce(binding->>'run',''),stage,coalesce(binding->'result'->>'actual_directory','') FROM development_request WHERE workspace_id=$1 AND id=$2 AND active FOR UPDATE`, i.WorkspaceID, auth).Scan(&key, &stage, &actual)
	if e != nil {
		return e
	}
	if key != "" {
		if stage != "ready" || actual == "" {
			return ErrDemandConflict
		}
		if e = run.Scan(key); e != nil {
			return e
		}
		demandID = auth
		var current bool
		// Freeze the selected assignment and resource through first enqueue. A
		// concurrent edit may have changed the document since resolution.
		e = tx.QueryRow(ctx, `SELECT true FROM issue i
 JOIN development_request a ON a.issue_id=i.id AND a.workspace_id=i.workspace_id
 JOIN project_resource pr ON pr.id=a.resource_id AND pr.project_id=i.project_id AND pr.workspace_id=i.workspace_id
 WHERE i.id=$1 AND a.id=$2 AND i.assignee_id=$3 AND i.assignee_type=$4 AND i.project_id=a.project_id
 AND pr.id=$5 AND pr.resource_ref=a.binding->'resource' AND coalesce(a.tech_doc_url,'')=$6
 FOR NO KEY UPDATE OF i FOR SHARE OF pr`, i.ID, auth, i.AssigneeID, i.AssigneeType, rid, v.TechDocURL).Scan(&current)
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if !current {
			return ErrDemandConflict
		}
	}
	input := protocol.MaterialInput{Interaction: interaction, TaskID: util.UUIDToString(i.ID), RunID: util.UUIDToString(run), PMO: v.PMO, SquadKind: "frontend", RequirementText: materialRequirement(i.Title, i.Description.String), Sources: []protocol.MaterialSource{}, SourceRevision: 1}
	if input.RequirementText != "" && !safeDemandText(input.RequirementText) {
		return ErrDemandInvalid
	}
	if v.TechDocURL != "" {
		input.Sources = append(input.Sources, protocol.MaterialSource{ID: "initial-tech-doc", Type: "tech-doc", URL: v.TechDocURL})
	}
	state := demandState{AuthorizationID: auth.String(), Interaction: interaction, Agent: p.AgentID, RoleKey: role, Squad: assignedSquad(i), TechDocURL: v.TechDocURL, SourceRevision: 1, Materials: &protocol.MaterialState{Version: 2, Input: input}}
	if state.Interaction {
		state.ExecutionMode = mode
		state.WorkspaceKey = util.UUIDToString(run)
	} else if mode != "in_place" {
		return ErrDemandForbidden
	}
	state.ActualDirectory = actual
	if key != "" {
		if e = tx.QueryRow(ctx, `SELECT binding->'result'->>'head',coalesce(binding->>'previous_run','') FROM development_request WHERE workspace_id=$1 AND id=$2`, i.WorkspaceID, auth).Scan(&state.PreparedHead, &state.PreviousWorkspace); e != nil {
			return e
		}
	}
	tag, e := tx.Exec(ctx, `UPDATE development_request SET demand_id=$3,run_id=$4,resource_id=$5,binding=binding||jsonb_build_object('daemon',$6::text,'mode',$7::text),stage='preparing',revision=revision+1 WHERE workspace_id=$1 AND id=$2 AND active AND run_id IS NULL`, i.WorkspaceID, auth, demandID, run, rid, daemon, mode)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return ErrDemandConflict
	}
	_, e = tx.Exec(ctx, `INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,state,run_id)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,'direct',$9,$10,'squad',$11,$12)`, demandID, i.WorkspaceID, i.ID, i.ProjectID, actor, rid, daemon, sub, v.PMO, v.Branch, state, run)
	if e != nil {
		return e
	}
	if key == "" {
		return tx.Commit(ctx)
	}
	// The device result is already durable. Attach the new run and the first
	// task atomically so a crash cannot leave a run with no work to claim.
	prepared, e := demandRead(ctx, tx, i.WorkspaceID, demandID, false, true)
	if e != nil {
		return e
	}
	first, e := s.queueDirect(ctx, tx, i, prepared)
	if e != nil {
		return e
	}
	prepared.TaskID = first.ID
	if e = prepared.save(ctx, tx); e != nil {
		return e
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	s.publishDeferredWorkflowHandoff(ctx, first)
	return nil
}

func (d *demandRecord) claimDirect(ctx context.Context, tx pgx.Tx, t db.AgentTaskQueue, device string, confirmCap bool) (*protocol.DemandContext, error) {
	if t.IsLeaderTask || t.ChatSessionID.Valid {
		return nil, nil
	}
	if d.Status == "released" {
		return nil, ErrDemandConflict
	}
	if err := d.checkConfirmationIssue(ctx, tx); err != nil {
		return nil, err
	}
	if d.State.Interaction {
		var valid bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM project_resource WHERE workspace_id=$1 AND project_id=$2 AND id=$3 AND resource_type='local_directory' AND resource_ref->>'daemon_id'=$4 AND coalesce(nullif(resource_ref->>'execution_mode',''),'in_place')=$5)`, d.WorkspaceID, d.ProjectID, d.ResourceID, device, d.State.ExecutionMode).Scan(&valid); err != nil || !valid {
			return nil, ErrDemandConflict
		}
	}
	if device != d.DaemonID {
		return nil, ErrDemandConflict
	}
	if d.State.Materials != nil {
		if err := d.pinMaterialInput(ctx, tx, t); err != nil {
			return nil, err
		}
	}
	recoverWrites := d.TaskID == t.ID && d.Status == "preparing" && d.State.RecoverWrites && d.State.Agent == t.AgentID
	d.State.RecoverWrites = false
	control := d.TaskID == t.ID && d.Phase == "deliver" && d.Status == "delivering"
	if d.Phase == "deliver" && !control {
		return nil, ErrDemandConflict
	}
	if d.TaskID.Valid && d.TaskID != t.ID && !control {
		old, e := db.New(tx).GetAgentTask(ctx, d.TaskID)
		if e != nil || !old.CompletedAt.Valid || d.Phase == "deliver" {
			return nil, ErrDemandConflict
		}
	}
	var role string
	e := tx.QueryRow(ctx, `SELECT b.package_key FROM resource_binding b JOIN issue i ON i.workspace_id=b.workspace_id AND i.id=$4 AND i.project_id=$5 WHERE b.workspace_id=$1 AND b.subscription_id=$2 AND b.object_id=$3 AND b.kind='agent' AND NOT b.withdrawn
 AND ((b.package_key='materials' AND i.assignee_type='agent' AND i.assignee_id=b.object_id) OR EXISTS (SELECT FROM resource_binding sb JOIN squad sq ON sq.workspace_id=sb.workspace_id AND sq.id=sb.object_id AND sq.archived_at IS NULL
 JOIN squad_member sm ON sm.squad_id=sq.id AND sm.member_type='agent' AND sm.member_id=b.object_id
 WHERE sb.workspace_id=b.workspace_id AND sb.subscription_id=b.subscription_id AND sb.kind='squad' AND sb.package_key='gflight-international-frontend' AND NOT sb.withdrawn))`, d.WorkspaceID, d.SubscriptionID, t.AgentID, d.IssueID, d.ProjectID).Scan(&role)
	if e != nil {
		return nil, ErrDemandForbidden
	}
	if role == "ui-test" && (d.State.UI == nil || d.TaskID != t.ID || d.State.UI.Candidate != d.State.CandidateTree) {
		return nil, ErrDemandForbidden
	}
	if d.State.UI != nil && role != "ui-test" {
		return nil, ErrDemandConflict
	}
	if !control {
		if d.State.ConfirmVersion == 1 && (d.confirmationStage() || role == "product" || role == "planning") && d.TaskID != t.ID {
			return nil, ErrDemandConflict
		}
		if m := d.State.Materials; m != nil && role != "materials" && (!m.HandedOff || m.Approval == nil) {
			return nil, ErrDemandConflict
		}
		returnToProduct := d.State.ConfirmVersion == 1 && d.Phase == "planning" && role == "product" && d.TaskID == t.ID && d.State.Planner.Valid
		if d.State.Answer != "" && (d.State.Agent != t.AgentID || (d.Phase != role && !returnToProduct)) {
			return nil, ErrDemandConflict
		}
		if d.Status == "deferred" {
			if role != "manual-test" || d.State.Manual == nil || d.State.Review == nil || d.State.Review.Verdict != "PASS" {
				return nil, ErrDemandForbidden
			}
			d.State.Manual.Stage = "collecting"
		} else if d.Status == "awaiting_user" || d.Status == "verifying" {
			return nil, ErrDemandConflict
		}
		if role == "manual-test" && (d.State.Manual == nil || d.State.Manual.Stage != "collecting") {
			return nil, ErrDemandConflict
		}
		if d.State.Previous == "review" && d.State.Blocks > 0 && (d.State.Blocks == 1 && role != "developer" || d.State.Blocks >= 2 && role != "senior") {
			return nil, ErrDemandConflict
		}
		if (role == "ui-test" || role == "review" || role == "manual-test") && !demandSHA.MatchString(d.State.CandidateTree) {
			return nil, ErrDemandConflict
		}
		if d.Status == "materials_conflict" && d.State.Choice == "" {
			return nil, ErrDemandConflict
		}
		if role == "review" && d.Phase != "review" && !t.RetryOfTaskID.Valid && !t.RerunOfTaskID.Valid {
			d.Round++
		}
		d.State.Agent = t.AgentID
		d.State.RoleKey = role
		d.TaskID = t.ID
		d.State.LastDirectTask = t.ID
		d.Status = "active"
		d.Phase = role
		d.State.AcceptanceResult = ""
		d.State.Commit = ""
		if role != "ui-test" && role != "review" && role != "manual-test" {
			d.State.Review = nil
			d.State.Diff = ""
		}
		d.State.Approval = nil
	}
	if role == "ui-test" && d.State.UI.Source == "" {
		d.State.UI.Source = t.ID.String()
	}
	d.Epoch++
	if _, e = tx.Exec(ctx, `UPDATE issue_question_execution SET status='running',epoch=$3,updated_at=now() WHERE workspace_id=$1 AND task_id=$2 AND status='queued'`, d.WorkspaceID, t.ID, d.Epoch); e != nil {
		return nil, e
	}
	d.State.ClaimRevision = d.Revision + 1
	d.BlockedReason = ""
	if e = d.save(ctx, tx); e != nil {
		return nil, e
	}
	c := &protocol.DemandContext{PreviousWorkspace: d.State.PreviousWorkspace, PreparedHead: d.State.PreparedHead, RecoverWrites: recoverWrites, Direct: true, Version: protocol.DemandVersion, Command: protocol.DemandExecute, TaskID: util.UUIDToString(t.ID), IssueID: util.UUIDToString(d.IssueID), WorkspaceID: util.UUIDToString(d.WorkspaceID), ProjectID: util.UUIDToString(d.ProjectID), DemandID: util.UUIDToString(d.ID), ResourceID: util.UUIDToString(d.ResourceID), DaemonID: device, Branch: d.Branch, PMO: d.PMO, RunID: util.UUIDToString(d.RunID), BaseSHA: d.BaseSHA, Epoch: d.Epoch, Revision: d.Revision, Phase: d.Phase, RoleKey: role, Choice: d.State.Choice, OldRun: d.State.OldRun, OldIssue: d.State.OldIssue, PreviousTree: d.State.CandidateTree}
	if role == "planning" || role == "product" {
		c.ConfirmVersion = d.State.ConfirmVersion
		c.Confirmation = d.State.Confirmation
		c.Decisions = d.State.Decisions
		c.Opinion = d.State.Opinion
	}
	c.BlockedCount = d.State.Blocks
	if d.State.Materials != nil {
		c.ConfigDigest = d.State.ConfigDigest
		c.Interaction, c.ExecutionMode, c.WorkspaceKey = d.State.Interaction, d.State.ExecutionMode, d.State.WorkspaceKey
		c.Materials = d.State.Materials
		c.Version = protocol.MaterialsInputVersion
		if !c.ValidExecutionVersion() {
			return nil, ErrDemandConflict
		}
	}
	if (role == "manual-test" || role == "ui-test" || control) && d.State.Review != nil {
		c.ReviewedDesign = d.State.Review.DesignDigest
		c.ReviewedSpec = d.State.Review.SpecDigest
		c.ReviewedBaseline = d.State.Review.BaselineDigest
	}
	c.UI = d.State.UI
	c.TechDocURL = d.State.TechDocURL
	c.SourceRevision = d.State.SourceRevision
	c.QuestionID = d.State.QuestionID
	c.Answer = d.State.Answer
	if role == "materials" {
		c.FeishuOwner = util.UUIDToString(d.ActorID)
		c.FeishuAccountReply = d.State.FeishuQuestion && c.QuestionID != "" && c.Answer != ""
	}
	if m := d.State.Manual; m != nil && m.Repairing {
		c.Feedback = m.Feedback
	}
	if control {
		c.Command = protocol.DemandDeliver
		c.Approval = d.State.Approval
		if c.Approval == nil {
			return nil, ErrDemandForbidden
		}
	}
	if c.ConfirmVersion == 1 && !confirmCap {
		return nil, ErrDemandConflict
	}
	return c, tx.Commit(ctx)
}

// A failed or unacknowledged import must remain selectable across restarts.
func (d *demandRecord) blockDirect(reason string) {
	d.Status = "blocked"
	d.BlockedReason = reason
	if d.Phase == "materials" && d.State.Choice == "reuse" && d.State.OldRun != "" {
		d.Status = "materials_conflict"
		d.State.Choice = ""
	}
}

func (d *demandRecord) reportDirect(ctx context.Context, s *TaskService, tx pgx.Tx, r protocol.DemandReport, task pgtype.UUID) error {
	tracked := d.State.ConfirmVersion == 1 && (r.Phase == "product" || r.Phase == "planning")
	before := d.Status
	var originalDigest string
	if tracked || d.State.Interaction {
		originalDigest = reportDigest(r)
		d.State.AppVersion = confirmationVersion(r.AppVersion)
		d.State.DaemonVersion = confirmationVersion(r.DaemonVersion)
		if seen, err := d.seenConfirmation(ctx, tx, terminalKey(r), originalDigest); seen || err != nil {
			return err
		}
		if tracked && (r.Revision != d.State.ClaimRevision || r.RunID != util.UUIDToString(d.RunID)) {
			return ErrDemandConflict
		}
	}
	if d.TaskID != task || r.Epoch != d.Epoch || r.Phase != d.Phase {
		return ErrDemandConflict
	}
	var questionEvent *events.Event
	materialHandoff := false
	var ev protocol.DirectEvidence
	if !uniqueJSON(r.Evidence, &ev) || len(ev.Diff) > 512*1024 {
		return ErrDemandInvalid
	}
	if ev.UI != nil && d.Phase != "ui-test" {
		return ErrDemandInvalid
	}
	if d.State.Interaction && r.Outcome == "completed" {
		if len(ev.ConfigDigest) != 64 || !demandSHA.MatchString(ev.ConfigDigest) || d.State.ConfigDigest != "" && d.State.ConfigDigest != ev.ConfigDigest {
			return ErrDemandConflict
		}
		d.State.ConfigDigest = ev.ConfigDigest
		d.State.ConstitutionSource = ev.ConstitutionSource
	}
	if ev.FeishuAccount && ev.MaterialAttempt == "" && d.State.Materials == nil {
		return ErrDemandInvalid
	}
	if ev.MaterialAttempt != "" && (r.Outcome != "completed" || ev.Question == "" || d.Phase != "materials") || ev.Question != "" && (r.Outcome != "completed" || !questionPhase(d.Phase) && !choicePhase(d.Phase)) || len(ev.Questions) > 0 && ev.Question == "" {
		return ErrDemandInvalid
	}
	if r.BaseSHA != "" {
		if !demandSHA.MatchString(r.BaseSHA) || d.BaseSHA != "" && d.BaseSHA != r.BaseSHA {
			return ErrDemandConflict
		}
		d.BaseSHA = r.BaseSHA
	}
	if r.RunID != "" {
		run, err := util.ParseUUID(r.RunID)
		if err != nil || d.RunID.Valid && d.RunID != run {
			return ErrDemandConflict
		}
		d.RunID = run
		d.FeatureRel = "specs/" + d.PMO
	}
	nextRole := ""
	if tracked && r.Outcome == "completed" {
		if !d.acceptConfirmation(ev) {
			r.Outcome = "failed"
			r.Reason = "analysis_invalid"
			if ev.Question != "" && !safeDemandText(ev.Question) {
				r.Reason = "question_invalid"
			}
			ev = protocol.DirectEvidence{}
		} else {
			nextRole = ev.Confirmation.Next
		}
	}
	if r.Outcome == "completed" {
		d.State.Choice = ""
		d.State.OldRun = ""
		d.State.OldIssue = ""
	}
	switch r.Outcome {
	case "prepared":
		if ev.ActualDirectory != "" {
			if !filepath.IsAbs(ev.ActualDirectory) || filepath.Clean(ev.ActualDirectory) != ev.ActualDirectory || ev.ActualBranch != d.Branch || d.State.ActualDirectory != "" && d.State.ActualDirectory != ev.ActualDirectory {
				return ErrDemandConflict
			}
			d.State.ActualDirectory = ev.ActualDirectory
		}
		if d.BaseSHA == "" || d.Phase == "deliver" {
			return ErrDemandInvalid
		}
	case "failed":
		if tracked {
			r.Reason = confirmationReason(r.Reason)
		}
		d.blockDirect(r.Reason)
		if (d.Phase == "deliver" || d.Phase == "manual-test" || d.Phase == "ui-test") && (r.Reason == "candidate_changed" || r.Reason == "staged_changes" || r.Reason == "unverified_business_changes") {
			d.State.Approval = nil
			d.State.UI = nil
			d.Phase = "developer"
			d.State.Review = nil
			if m := d.State.Manual; m != nil {
				m.Stage = "repair"
				m.Repairing = true
				m.ReportDigest = ""
				m.Feedback = ""
			}
		}
		if ev.OldRun != "" {
			if _, e := util.ParseUUID(ev.OldIssue); e != nil {
				return ErrDemandInvalid
			}
			if _, e := util.ParseUUID(ev.OldRun); e != nil {
				return ErrDemandInvalid
			}
			var permitted bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM demand_workspace WHERE workspace_id=$1 AND issue_id::text=$2 AND project_id=$3 AND actor_id=$4 AND run_id::text=$5 AND resource_id=$6 AND pmo=$7 AND active_task_id IS NULL)`, d.WorkspaceID, ev.OldIssue, d.ProjectID, d.ActorID, ev.OldRun, d.ResourceID, d.PMO).Scan(&permitted); err != nil {
				return err
			}
			if !permitted {
				d.BlockedReason = "prior_run_unavailable"
				d.TaskID = pgtype.UUID{}
				break
			}
			d.State.OldRun = ev.OldRun
			d.State.OldIssue = ev.OldIssue
			d.Status = "materials_conflict"
			d.State.Choice = ""
		}
		d.TaskID = pgtype.UUID{}
	case "completed":
		if d.Phase == "deliver" {
			if d.State.Approval == nil || ev.Commit != "" && !demandSHA.MatchString(ev.Commit) || (ev.Commit == "") != (d.State.Diff == "") {
				return ErrDemandConflict
			}
			if d.State.Interaction {
				a := d.State.Approval
				if ev.Delivery == nil || *ev.Delivery != (protocol.DeliveryReceipt{Commit: ev.Commit, Parent: a.Head, Tree: a.CandidateTree, Report: a.ReportDigest}) || a.CandidateTree != d.State.CandidateTree || a.Head != d.State.Head || d.State.Manual == nil || a.ReportDigest != d.State.Manual.ReportDigest || d.State.Manual.FinalAction != "confirm_local" {
					return ErrDemandConflict
				}
			}
			d.State.Commit = ev.Commit
			d.State.AcceptanceResult = "passed"
			d.Status = "released"
			d.Phase = "complete"
			d.State.Approval = nil
		} else {
			if !d.RunID.Valid || !demandSHA.MatchString(ev.Tree) || d.BaseSHA == "" {
				return ErrDemandInvalid
			}
			if (d.State.RoleKey == "ui-test" || d.State.RoleKey == "manual-test" || d.State.RoleKey == "review") && (ev.Tree != d.State.CandidateTree || ev.Diff != d.State.Diff) {
				return ErrDemandConflict
			}
			if d.Phase == "materials" && ev.Question != "" && ((d.State.CandidateTree == "" && ev.Diff != "") || (d.State.CandidateTree != "" && ev.Tree != d.State.CandidateTree)) {
				return ErrDemandConflict
			}
			d.State.Head = d.BaseSHA
			d.State.CandidateTree = ev.Tree
			d.State.Diff = ev.Diff
			d.State.Previous = d.Phase
			// Product needs the initiator's scope decision to update the spec.
			if nextRole != "product" {
				d.State.Answer = ""
			}
			if ev.Question != "" {
				var err error
				questionEvent, err = d.ask(ctx, tx, task, ev)
				if err != nil {
					return err
				}
			} else {
				if m := d.State.Materials; m != nil && d.Phase == "materials" {
					if m.HandedOff || m.Approval == nil || ev.MaterialBasis == nil || m.Basis == nil || ev.MaterialBasis.BasisDigest != m.Approval.BasisDigest || ev.MaterialBasis.BasisDigest != m.Basis.BasisDigest {
						return ErrDemandConflict
					}
					m.HandedOff = true
					materialHandoff = true
				}
				if choicePhase(d.Phase) {
					d.State.Confirmation = nil
				}
				d.State.QuestionID = ""
				d.State.MaterialAttempt = ""
				d.State.FeishuQuestion = false
				switch d.Phase {
				case "ui-test":
					ui := d.State.UI
					if err := d.acceptUI(ev.UI); err != nil {
						return err
					}
					if ev.UI == nil && !ui.Independent {
						switch ui.Action.Action {
						case "manual":
							d.State.Manual.Stage = "collecting"
							nextRole = "manual-test"
						case "repair":
							m := d.State.Manual
							m.Stage = "repair"
							m.Repairing = true
							m.Feedback = strings.Join(ui.Prompt.Lines, "\n")
							d.State.Review = nil
							nextRole = "developer"
						}
					}
				case "review":
					if err := d.finishReview(ev.Review, task); err != nil {
						return err
					}
				case "manual-test":
					if ev.Plan == nil || ev.Plan.TaskID != util.UUIDToString(task) {
						return ErrDemandInvalid
					}
					if err := d.checklist(ev.Plan); err != nil {
						return err
					}
				default:
					d.Status = "ready"
				}
			}
		}
		d.TaskID = pgtype.UUID{}
	default:
		return ErrDemandInvalid
	}
	var next db.AgentTaskQueue
	if materialHandoff || nextRole != "" {
		if materialHandoff {
			nextRole = "product"
		}
		if nextRole == "product" && d.Phase == "planning" {
			d.State.Planner = d.State.Agent
		}
		if err := d.selectDirectRole(ctx, tx, nextRole); err != nil {
			return err
		}
		if nextRole == "planning" && d.State.Planner.Valid && d.State.Planner != d.State.Agent {
			return ErrDemandConflict
		}
		if !materialHandoff {
			d.State.Confirmation = nil
		}
		issue, err := db.New(tx).GetIssue(ctx, d.IssueID)
		if err != nil {
			return err
		}
		next, err = s.queueDirect(ctx, tx, issue, d)
		if err != nil {
			return err
		}
		d.TaskID = next.ID
		d.Status = "preparing"
	}
	if r.Outcome == "completed" && r.Phase == "review" && d.Phase == "review" && d.State.Review != nil && d.State.Review.Verdict == "PASS" && d.State.Manual != nil && d.State.Manual.Repairing {
		if err := d.selectDirectRole(ctx, tx, "manual-test"); err != nil {
			return err
		}
		issue, err := db.New(tx).GetIssue(ctx, d.IssueID)
		if err != nil {
			return err
		}
		next, err = s.queueDirect(ctx, tx, issue, d)
		if err != nil {
			return err
		}
		d.TaskID = next.ID
		d.Status = "preparing"
	}
	if r.Outcome != "prepared" {
		result, reason := "completed", ""
		if d.Status == "awaiting_user" {
			result = "needs_input"
		}
		if r.Outcome == "failed" {
			result = "failed"
			reason = confirmationReason(r.Reason)
		}
		if _, err := tx.Exec(ctx, `UPDATE issue_question_execution SET status=$4,reason=$5,expected_revision=$6,updated_at=now(),due_at=NULL WHERE workspace_id=$1 AND task_id=$2 AND epoch=$3 AND status='running'`, d.WorkspaceID, task, d.Epoch, result, reason, d.Revision+1); err != nil {
			return err
		}
	}
	if tracked || d.State.Interaction {
		result := r.Outcome
		if r.Outcome == "failed" {
			result = confirmationReason(r.Reason)
		}
		if err := d.logConfirmation(ctx, tx, terminalKey(r), originalDigest, "daemon", before, result); err != nil {
			return err
		}
	}
	if err := d.save(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if questionEvent != nil && s.Bus != nil {
		s.Bus.Publish(*questionEvent)
	}
	if next.ID.Valid {
		s.publishDeferredWorkflowHandoff(ctx, next)
	}
	return nil
}

// Both explicit retry paths must decide before clearing the failure reason.
// The daemon still checks the recorded edits against the working tree.
func (d *demandRecord) canRecoverWrites() bool {
	return d.Status == "blocked" && (d.Phase == "developer" || d.Phase == "senior") &&
		(d.BlockedReason == "member_failed" || d.BlockedReason == "missing_receipt" || d.BlockedReason == "candidate_changed")
}

// Start and retry use the same local resource and normal task admission.
func (s *TaskService) changeDirect(ctx context.Context, i db.Issue, actor pgtype.UUID, op string, r DemandRequest) (json.RawMessage, error) {
	if op == "start" {
		if r.Development == nil || !i.AssigneeID.Valid {
			return nil, ErrDemandInvalid
		}
		v, e := normalizeDevelopment(*r.Development)
		if e != nil {
			return nil, e
		}
		aid := i.AssigneeID
		if i.AssigneeType.String == "squad" {
			tx, e := s.TxStarter.Begin(ctx)
			if e != nil {
				return nil, e
			}
			e = tx.QueryRow(ctx, `SELECT a.object_id FROM resource_binding a JOIN resource_binding b ON b.subscription_id=a.subscription_id AND b.workspace_id=a.workspace_id WHERE a.workspace_id=$1 AND b.kind='squad' AND b.object_id=$2 AND a.kind='agent' AND a.package_key='materials' AND NOT a.withdrawn AND NOT b.withdrawn`, i.WorkspaceID, i.AssigneeID).Scan(&aid)
			tx.Rollback(ctx)
			if e != nil {
				return nil, ErrDemandForbidden
			}
		} else if i.AssigneeType.String != "agent" {
			return nil, ErrDemandInvalid
		}
		a, e := s.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: aid, WorkspaceID: i.WorkspaceID})
		if e != nil || !CanMemberInvokeAgent(ctx, s.Queries, a, actor, i.WorkspaceID) {
			return nil, ErrDemandForbidden
		}
		auth, e := s.resolveDevelopment(ctx, i, actor, v, r)
		if e != nil {
			return nil, e
		}
		if e = s.bindDirect(ctx, i, db.CreateAgentTaskParams{Workbench: true, AgentID: aid, RuntimeID: a.RuntimeID, OriginatorUserID: actor}, v, r.ResourceID, auth); e != nil {
			if errors.Is(e, ErrDemandForbidden) {
				return s.blockBinding(ctx, i, actor, aid, auth, r.Revision)
			}
			return nil, e
		}
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	d, e := demandRead(ctx, tx, i.WorkspaceID, i.ID, true, true)
	if e != nil {
		return nil, e
	}
	if d.WorkflowVersion != "direct" || (d.ActorID != actor && op != "start" && op != "resume") || d.ProjectID != i.ProjectID {
		return nil, ErrDemandForbidden
	}
	if op != "start" && op != "resume" && d.State.Interaction && !r.Interaction {
		return nil, fmt.Errorf("%w: upgrade for frontend_interaction_v1", ErrDemandConflict)
	}
	if op == "start" && (d.TaskID.Valid || d.State.LastDirectTask.Valid) {
		return d.view()
	}
	if op == "resume" && d.ActorID != actor {
		a, err := db.New(tx).GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: d.State.Agent, WorkspaceID: i.WorkspaceID})
		if err != nil || !CanMemberInvokeAgent(ctx, db.New(tx), a, actor, i.WorkspaceID) {
			return nil, ErrDemandForbidden
		}
	}
	if op == "resume" && r.RunID != "" && r.RunID != d.RunID.String() {
		return nil, ErrDemandConflict
	}
	before := d.Status
	var card db.IssueQuestion
	secret := d.State.FeishuQuestion
	if op == "decision" && d.Status == "awaiting_user" && d.State.QuestionID != "" && r.QuestionID == d.State.QuestionID && r.Choice != "feedback" {
		card, e = db.New(tx).FindIssueQuestion(ctx, db.FindIssueQuestionParams{WorkspaceID: d.WorkspaceID, IssueID: i.ID, Source: "direct", AskKey: d.questionKey()})
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return nil, e
		}
		if card.ID.Valid && card.Delivery != "sent" {
			if d.State.Interaction {
				return nil, ErrDemandConflict
			}
			card = db.IssueQuestion{}
		}
	}
	action := d.confirmationStage() && (op == "decision" || op == "cancel")
	if action && d.State.Interaction && op == "decision" && (r.Choice == "answer" || r.Choice == "resolve_analysis") {
		if r.Phase != d.Phase || strings.TrimSpace(r.ReplyID) == "" || len(r.ReplyID) > 128 {
			return nil, ErrDemandConflict
		}
		r.RequestID = r.ReplyID
	}
	key := "decision:" + r.RequestID
	digest := manualHash([]any{op, r})
	if action {
		if r.DemandID != util.UUIDToString(d.ID) || r.RunID != util.UUIDToString(d.RunID) {
			return nil, ErrDemandConflict
		}
		if seen, err := d.seenConfirmation(ctx, tx, key, digest); err != nil {
			return nil, err
		} else if seen {
			return d.view()
		}
	}
	if r.Choice == "start_ui_test" && r.ReplyID == "" {
		r.ReplyID = r.RequestID
	}
	if op == "decision" && !action {
		replay, err := d.replay(ctx, tx, r)
		if err != nil {
			return nil, err
		}
		if replay != nil {
			return replay, nil
		}
	}
	if op == "resume" && (r.DemandID == "" || r.DemandID == d.ID.String()) {
		if d.TaskID.Valid && d.Status == "preparing" {
			return d.view()
		}
		r.DemandID = d.ID.String()
		if r.Revision == 0 {
			r.Revision = d.Revision
		}
	}
	if op != "start" && (r.DemandID != util.UUIDToString(d.ID) || r.Revision != d.Revision) {
		return nil, ErrDemandConflict
	}
	if op != "start" && d.State.Interaction {
		if err := d.checkConfirmationIssue(ctx, tx); err != nil {
			return nil, err
		}
	}
	if d.TaskID.Valid && !card.ID.Valid {
		previous, err := db.New(tx).GetAgentTask(ctx, d.TaskID)
		if err != nil || !previous.CompletedAt.Valid {
			return nil, ErrDemandConflict
		}
		d.TaskID = pgtype.UUID{}
	}
	enqueue := true
	switch op {
	case "start":
		if d.Status != "preparing" {
			return d.view()
		}
	case "resume":
		if d.Phase == "deliver" || d.Status != "blocked" && d.Status != "materials_conflict" {
			return nil, ErrDemandConflict
		}
		if d.State.OldRun != "" {
			if r.Choice == "" {
				r.Choice = d.State.Choice
			}
			if r.Choice != "reuse" && r.Choice != "fresh" {
				return nil, ErrDemandInvalid
			}
			old, err := util.ParseUUID(d.State.OldIssue)
			if err != nil {
				return nil, ErrDemandConflict
			}
			var ok bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM demand_workspace WHERE issue_id=$1 AND workspace_id=$2 AND project_id=$3 AND actor_id=$4 AND run_id::text=$5 AND active_task_id IS NULL)`, old, d.WorkspaceID, d.ProjectID, actor, d.State.OldRun).Scan(&ok); err != nil || !ok {
				return nil, ErrDemandForbidden
			}
			d.State.Choice = r.Choice
		}
		if r.Choice == "return_product" {
			if !d.State.Interaction || d.State.ConfirmVersion != 1 || d.Status != "blocked" || (d.Phase != "developer" && d.Phase != "senior") || d.State.UI != nil || d.State.OldRun != "" {
				return nil, ErrDemandConflict
			}
			if err := d.selectDirectRole(ctx, tx, "product"); err != nil {
				return nil, err
			}
			d.State.Approval = nil
			d.State.Manual = nil
			d.State.Review = nil
			d.State.Confirmation = nil
			d.State.Decisions = nil
			d.State.QuestionID = ""
			d.State.Question = ""
			d.State.Answer = ""
			d.State.Blocks = 0
			d.State.RecoverWrites = false
			d.Phase = "product"
			d.Status = "preparing"
			d.BlockedReason = ""
			break
		}
		if d.Phase == "developer" && d.State.RoleKey != "developer" {
			if err := d.selectDirectRole(ctx, tx, "developer"); err != nil {
				return nil, err
			}
		}
		d.State.RecoverWrites = d.canRecoverWrites()
		if d.Phase == "deliver" && d.State.Approval != nil {
			d.Status = "delivering"
		} else {
			d.Status = "preparing"
		}
	case "decision":
		if r.UI != nil {
			enqueue, e = d.decideUI(ctx, tx, r)
		} else if d.State.UI != nil {
			return nil, ErrDemandConflict
		} else if r.Choice == "start_ui_test" {
			enqueue, e = d.startUI(r)
		} else if choicePhase(d.Phase) && d.State.Confirmation != nil && d.Status == "awaiting_user" {
			if !card.ID.Valid || r.Choice != "answer" || r.Phase != d.Phase || r.RunID != d.RunID.String() {
				return nil, ErrDemandConflict
			}
			enqueue, e = d.confirmationAction(ctx, tx, op, r)
		} else if action {
			if err := d.checkConfirmationIssue(ctx, tx); err != nil {
				return nil, err
			}
			enqueue, e = d.confirmationAction(ctx, tx, op, r)
		} else {
			if r.Choice == "submit_manual_batch" || r.Choice == "save_manual_draft" {
				if !d.State.Interaction {
					return nil, ErrDemandConflict
				}
				if e = d.validateImages(ctx, tx, r.Paths); e != nil {
					return nil, e
				}
			} else if r.FinalAction != "" || r.Paths != nil || d.State.Interaction && r.Choice == "accept_commit" {
				return nil, ErrDemandInvalid
			}
			enqueue, e = d.decide(actor, r)
			if e == nil && r.Choice == "submit_manual_batch" && r.FinalAction == "confirm_local" {
				if e = d.seal(ctx, tx); e != nil {
					return nil, e
				}
				approved := r
				approved.Choice = "accept_commit"
				approved.ReportDigest = d.State.Manual.ReportDigest
				enqueue, e = d.decide(actor, approved)
			}
		}

		if e == nil && enqueue && d.Phase != "deliver" {
			role := "manual-test"
			original := d.State.Agent
			restore := action || r.Choice == "answer" || r.Choice == "replace_tech_doc" || r.Choice == "withdraw_tech_doc" || materialAction(r.Choice)
			if r.UI != nil || r.Choice == "start_ui_test" {
				role = "ui-test"
			} else if restore {
				role = d.Phase
			} else if r.Choice == "repair" {
				role = "developer"
			}
			e = d.selectDirectRole(ctx, tx, role)
			if e == nil && restore && original != d.State.Agent {
				return nil, ErrDemandConflict
			}
		}
		if e != nil {
			return nil, e
		}
	case "cancel":
		if action {
			enqueue, e = d.confirmationAction(ctx, tx, op, r)
			if e != nil {
				return nil, e
			}
			break
		}
		if d.Status != "materials_conflict" {
			return nil, ErrDemandConflict
		}
		d.Status = "released"
		enqueue = false
	default:
		return nil, ErrDemandInvalid
	}
	if action {
		if d.Status != "awaiting_user" {
			if e = d.finishWait(ctx, tx); e != nil {
				return nil, e
			}
		}
		if e = d.logConfirmation(ctx, tx, key, digest, "member", before, op); e != nil {
			return nil, e
		}
	}
	deferred := enqueue && card.ID.Valid
	if deferred {
		d.TaskID = pgtype.UUID{}
		if r.ReplyID == "" {
			r.ReplyID = r.RequestID
		}
	}
	var task db.AgentTaskQueue
	if enqueue && !deferred {
		// A deferred session was assigned directly to the tester. Restore the original
		// squad for the repair so member mentions retain the same dispatch policy.
		if (op == "decision" && r.Choice == "repair" || op == "resume" && d.Phase == "developer" && d.State.RoleKey == "manual-test") && d.State.Squad.Valid && i.AssigneeType.String == "agent" {
			tag, err := tx.Exec(ctx, `UPDATE issue i SET assignee_id=$1,assignee_type='squad',revision=revision+1,updated_at=now()
 WHERE i.workspace_id=$2 AND i.id=$3 AND i.assignee_type='agent'
 AND EXISTS(SELECT FROM resource_binding b WHERE b.workspace_id=$2 AND b.subscription_id=$4 AND b.kind='agent' AND b.package_key='manual-test' AND b.object_id=i.assignee_id AND NOT b.withdrawn)
 AND EXISTS(SELECT FROM resource_binding b JOIN squad sq ON sq.id=b.object_id AND sq.workspace_id=b.workspace_id AND sq.archived_at IS NULL WHERE b.workspace_id=$2 AND b.subscription_id=$4 AND b.kind='squad' AND b.object_id=$1 AND NOT b.withdrawn)`, d.State.Squad, d.WorkspaceID, d.IssueID, d.SubscriptionID)
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() != 1 {
				return nil, ErrDemandConflict
			}
			i.AssigneeID = d.State.Squad
			i.AssigneeType.String = "squad"
		}
		if op == "resume" {
			task, e = s.queueDirectBy(ctx, tx, i, d, actor)
		} else {
			task, e = s.queueDirect(ctx, tx, i, d)
		}
		if e != nil {
			return nil, e
		}
		d.TaskID = task.ID
	}
	if op == "decision" && !action && !deferred && r.Choice != "save_manual_draft" && r.ReplyID != "" {
		if e = d.saveStepReply(ctx, tx, r); e != nil {
			return nil, e
		}
	}
	if op == "decision" && !action && r.Choice == "save_manual_draft" {
		_, e = tx.Exec(ctx, `UPDATE demand_workspace SET state=$3 WHERE workspace_id=$1 AND id=$2`, d.WorkspaceID, d.ID, d.State)
	} else {
		e = d.save(ctx, tx)
	}
	if e != nil {
		return nil, e
	}
	if deferred {
		if e = d.saveCardReply(ctx, tx, card, r, card.SourceTask, secret); e != nil {
			return nil, e
		}
	}
	if op == "decision" && !action {
		if d.State.Interaction && (materialAction(r.Choice) || r.Choice == "submit_manual_batch") {
			if e = d.logConfirmation(ctx, tx, "manual:"+r.ReplyID, digest, "member", before, r.Choice); e != nil {
				return nil, e
			}
		}
		if e = d.recordReply(ctx, tx, r); e != nil {
			return nil, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	if deferred {
		// The answer is committed. A failed enqueue remains eligible for the next sweep.
		if err := s.advanceQuestion(ctx, i.WorkspaceID, i.ID, r.ReplyID); err == nil {
			if view, err := s.GetDemand(ctx, i.WorkspaceID, i.ID, actor); err == nil {
				return view, nil
			}
		}
	} else if enqueue {
		s.publishDeferredWorkflowHandoff(ctx, task)
	}
	return d.view()
}

func (d *demandRecord) selectDirectRole(ctx context.Context, tx pgx.Tx, role string) error {
	e := tx.QueryRow(ctx, `SELECT a.object_id FROM resource_binding a JOIN squad_member sm ON sm.member_id=a.object_id AND sm.member_type='agent'
 JOIN resource_binding b ON b.object_id=sm.squad_id AND b.workspace_id=a.workspace_id AND b.subscription_id=a.subscription_id
 WHERE a.workspace_id=$1 AND a.subscription_id=$2 AND a.kind='agent' AND a.package_key=$3 AND NOT a.withdrawn
 AND b.kind='squad' AND b.package_key='gflight-international-frontend' AND NOT b.withdrawn`, d.WorkspaceID, d.SubscriptionID, role).Scan(&d.State.Agent)
	if e != nil {
		return ErrDemandForbidden
	}
	agent, err := db.New(tx).GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: d.State.Agent, WorkspaceID: d.WorkspaceID})
	if err != nil || agent.ArchivedAt.Valid || !CanMemberInvokeAgent(ctx, db.New(tx), agent, d.ActorID, d.WorkspaceID) {
		return ErrDemandForbidden
	}
	return nil
}

func (s *TaskService) queueDirect(ctx context.Context, tx pgx.Tx, i db.Issue, d *demandRecord) (db.AgentTaskQueue, error) {
	return s.queueDirectBy(ctx, tx, i, d, d.ActorID)
}
func (s *TaskService) queueDirectBy(ctx context.Context, tx pgx.Tx, i db.Issue, d *demandRecord, operator pgtype.UUID) (db.AgentTaskQueue, error) {
	if err := d.checkConfirmationIssue(ctx, tx); err != nil {
		return db.AgentTaskQueue{}, err
	}
	var marker string
	if d.State.Interaction {
		marker = d.State.WorkspaceKey
	}
	return s.queueDevelopmentTask(ctx, tx, i, d.State.Agent, operator, "managed_workspace", marker)
}

// Keep assignment and handoff on the same issue admission and queue path.
// The marker is stamped before commit so a daemon never sees an unbound task.
func (s *TaskService) queueDevelopmentTask(ctx context.Context, tx pgx.Tx, i db.Issue, agent, operator pgtype.UUID, key, value string) (db.AgentTaskQueue, error) {
	issue := i
	issue.AssigneeID = agent
	issue.AssigneeType = pgtype.Text{String: "agent", Valid: true}
	return s.enqueueIssueTaskWithAdmission(ctx, issue, pgtype.UUID{}, nil, true, "", operator, pgtype.UUID{}, pgtype.Timestamptz{}, OriginDerived, false, true, func(p db.CreateAgentTaskParams) (db.AgentTaskQueue, error) {
		p.FireAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
		if i.AssigneeType.String == "squad" {
			p.UsageSquadID = i.AssigneeID
		}
		task, e := db.New(tx).CreateAgentTask(ctx, p)
		if e != nil || value == "" {
			return task, e
		}
		e = tx.QueryRow(ctx, `UPDATE agent_task_queue SET context=COALESCE(context,'{}'::jsonb)||jsonb_build_object($2::text,$3::text) WHERE id=$1 RETURNING context`, task.ID, key, value).Scan(&task.Context)
		return task, e
	})
}
