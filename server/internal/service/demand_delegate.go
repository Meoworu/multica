package service

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Accept an explicit, standalone development object. Quoted examples and
// unrelated task prose must not turn a discussion into a development run.
func delegatedInput(text string) (protocol.Development, bool, error) {
	var envelope struct {
		Development *protocol.Development `json:"development"`
	}
	found := false
	fenced := false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || !strings.HasPrefix(line, "{") || !strings.Contains(line, `"development"`) {
			continue
		}
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.DisallowUnknownFields()
		if found || !uniqueJSON([]byte(line), &envelope) || decoder.Decode(&envelope) != nil || envelope.Development == nil {
			return protocol.Development{}, true, ErrDemandInvalid
		}
		found = true
	}
	if !found {
		return protocol.Development{}, false, nil
	}
	v, err := normalizeDevelopment(*envelope.Development)
	return v, true, err
}

// StartDelegatedDemand accepts a resolved direct-squad leader handoff only when
// the persisted comment, source run and target belong to this issue and squad.
func (s *TaskService) StartDelegatedDemand(ctx context.Context, i db.Issue, c db.Comment, target pgtype.UUID) (bool, error) {
	if s == nil || s.TxStarter == nil || os.Getenv("MULTICA_LOCAL_MODE") != "1" || i.AssigneeType.String != "squad" || c.AuthorType != "agent" || !c.SourceTaskID.Valid {
		return false, nil
	}
	dev, found, err := delegatedInput(c.Content)
	if err != nil {
		return found, err
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return true, err
	}
	var actor pgtype.UUID
	err = tx.QueryRow(ctx, `SELECT src.originator_user_id FROM issue i
 JOIN squad sq ON sq.workspace_id=i.workspace_id AND sq.id=i.assignee_id AND sq.archived_at IS NULL AND sq.handoff_mode='direct'
 JOIN comment c ON c.workspace_id=i.workspace_id AND c.issue_id=i.id AND c.author_type='agent' AND c.author_id=sq.leader_id AND c.deleted_at IS NULL
 JOIN agent_task_queue src ON src.id=c.source_task_id AND src.issue_id=i.id AND src.is_leader_task AND src.squad_id=sq.id AND src.agent_id=sq.leader_id
 JOIN resource_binding b ON b.workspace_id=i.workspace_id AND b.kind='squad' AND b.object_id=sq.id AND b.package_key='gflight-international-frontend' AND NOT b.withdrawn
 JOIN resource_binding a ON a.workspace_id=i.workspace_id AND a.subscription_id=b.subscription_id AND a.kind='agent' AND a.package_key='materials' AND NOT a.withdrawn
 WHERE i.workspace_id=$1 AND i.id=$2 AND i.assignee_type='squad' AND i.assignee_id=$3 AND i.project_id=$4 AND c.id=$5 AND c.source_task_id=$6 AND c.content=$7 AND a.object_id=$8`, i.WorkspaceID, i.ID, i.AssigneeID, i.ProjectID, c.ID, c.SourceTaskID, c.Content, target).Scan(&actor)
	defer tx.Rollback(ctx)
	if errors.Is(err, pgx.ErrNoRows) && !found {
		return false, nil
	}
	if err != nil || !actor.Valid {
		return true, ErrDemandForbidden
	}
	var saved protocol.Development
	var auth pgtype.UUID
	var revision int64
	err = tx.QueryRow(ctx, `SELECT id,revision,pmo,branch,coalesce(tech_doc_url,'') FROM development_request WHERE workspace_id=$1 AND issue_id=$2 AND project_id=$3 AND active`, i.WorkspaceID, i.ID, i.ProjectID).Scan(&auth, &revision, &saved.PMO, &saved.Branch, &saved.TechDocURL)
	if err != nil || found && saved != dev {
		return true, ErrDemandConflict
	}
	if err = tx.Commit(ctx); err != nil {
		return true, err
	}
	_, err = s.ChangeDemand(ctx, i, actor, "start", DemandRequest{RequestID: auth.String(), AuthorizationID: auth.String(), Revision: revision, Entry: "direct", Development: &saved})
	return true, err
}

// Ordinary comments remain visible in the thread but cannot consume a question.
func (s *TaskService) WaitingForDemandAnswer(ctx context.Context, i db.Issue) bool {
	if s == nil || s.TxStarter == nil || os.Getenv("MULTICA_LOCAL_MODE") != "1" || i.Status != "awaiting_confirmation" {
		return false
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return true
	}
	defer tx.Rollback(ctx)
	var waiting bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM demand_workspace WHERE workspace_id=$1 AND issue_id=$2 AND workflow_version IN ('direct','general-v1') AND status='awaiting_user' AND state->>'question_id'<>'')`, i.WorkspaceID, i.ID).Scan(&waiting)
	return err != nil || waiting
}

// Serialize explicit starts before binding a project resource. Delegations can
// only consume a user-selected target, never infer one from comment text.
func (s *TaskService) resolveDevelopment(ctx context.Context, i db.Issue, actor pgtype.UUID, v protocol.Development, r DemandRequest) (pgtype.UUID, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return pgtype.UUID{}, err
	}
	defer tx.Rollback(ctx)
	var id, project pgtype.UUID
	var saved protocol.Development
	var stage, key string
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "demand-"+i.ID.String()); err != nil {
		return id, err
	}
	err = tx.QueryRow(ctx, `SELECT id,project_id,pmo,branch,coalesce(tech_doc_url,''),stage,coalesce(binding->>'run','') FROM development_request WHERE workspace_id=$1 AND issue_id=$2 AND active FOR UPDATE`, i.WorkspaceID, i.ID).Scan(&id, &project, &saved.PMO, &saved.Branch, &saved.TechDocURL, &stage, &key)
	if err == nil {
		if project != i.ProjectID {
			return id, ErrDemandForbidden
		}
		if key != "" && (stage == "pending" || stage == "claiming" || stage == "retry" || stage == "blocked") {
			return id, ErrDemandConflict
		}
		if saved != v || r.AuthorizationID != "" && id.String() != r.AuthorizationID {
			return id, ErrDemandConflict
		}
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	if r.AuthorizationID != "" {
		return id, ErrDemandConflict
	}
	id = dbid.NewV7()
	_, err = tx.Exec(ctx, `INSERT INTO development_request(id,workspace_id,issue_id,project_id,actor_id,squad_id,pmo,branch,tech_doc_url,binding,stage)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,jsonb_build_object('request_id',$10::text),'requested')`, id, i.WorkspaceID, i.ID, i.ProjectID, actor, assignedSquad(i), v.PMO, v.Branch, v.TechDocURL, r.RequestID)
	if err != nil {
		return id, err
	}
	return id, tx.Commit(ctx)
}

func pendingDevelopment(ctx context.Context, tx pgx.Tx, ws, issue, actor pgtype.UUID) (json.RawMessage, error) {
	var d demandRecord
	var stage string
	var binding struct {
		Run    string                      `json:"run"`
		Result *protocol.PreparationResult `json:"result"`
	}
	err := tx.QueryRow(ctx, `SELECT id,revision,project_id,pmo,branch,coalesce(tech_doc_url,''),CASE WHEN changed THEN 'resource_changed' ELSE reason END,CASE WHEN changed THEN 'blocked' ELSE stage END,binding,actor_id FROM development_request a CROSS JOIN LATERAL (SELECT a.resource_id IS NOT NULL AND NOT EXISTS(SELECT FROM project_resource p WHERE p.id=a.resource_id AND p.project_id=a.project_id AND p.resource_ref=a.binding->'resource') AS changed) availability
 WHERE workspace_id=$1 AND issue_id=$2 AND active AND run_id IS NULL`, ws, issue).Scan(&d.ID, &d.Revision, &d.ProjectID, &d.PMO, &d.Branch, &d.State.TechDocURL, &d.BlockedReason, &stage, &binding, &actor)
	if err != nil {
		return nil, err
	}
	d.WorkspaceID, d.IssueID, d.ActorID = ws, issue, actor
	d.State.AuthorizationID = d.ID.String()
	d.State.Agent = pgtype.UUID{}
	d.Status, d.Phase, d.WorkflowVersion, d.Round = "blocked", "binding", "direct", 1
	if binding.Run != "" {
		d.Phase = "preparation"
		d.Status = stage
		if stage == "assigned" {
			var completed bool
			var result string
			if err := tx.QueryRow(ctx, `SELECT t.id,t.completed_at IS NOT NULL,t.status FROM development_request a JOIN agent_task_queue t ON t.id::text=a.binding->>'assigned_task' AND t.issue_id=a.issue_id WHERE a.id=$1`, d.ID).Scan(&d.TaskID, &completed, &result); err != nil {
				return nil, err
			}
			d.Status = "active"
			if completed {
				d.TaskID = pgtype.UUID{}
				d.Status = "ready"
				if result != "completed" {
					d.Status, d.BlockedReason = "blocked", "dispatch_unavailable"
				}
			}
		}
		d.Preparation = binding.Result
		if d.Preparation == nil {
			d.Preparation = &protocol.PreparationResult{}
		}
	}
	return d.view()
}

func (s *TaskService) blockBinding(ctx context.Context, i db.Issue, actor, agent, id pgtype.UUID, revision int64) (json.RawMessage, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var next int64
	err = tx.QueryRow(ctx, `UPDATE development_request SET stage='blocked',reason='resource_missing',revision=revision+1 WHERE workspace_id=$1 AND issue_id=$2 AND id=$3 AND active AND run_id IS NULL AND ($4::bigint=revision OR ($4=0 AND stage IN ('authorized','requested'))) RETURNING revision`, i.WorkspaceID, i.ID, id, revision).Scan(&next)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDemandConflict
	}
	if err != nil {
		return nil, err
	}
	d := demandRecord{ID: id, WorkspaceID: i.WorkspaceID, IssueID: i.ID, ActorID: actor, Revision: next, Phase: "binding", State: demandState{Agent: agent, AuthorizationID: id.String()}}
	if err = d.postStep(ctx, tx, "binding", "binding", "resource_missing", []string{"start"}); err != nil {
		return nil, err
	}
	view, err := pendingDevelopment(ctx, tx, i.WorkspaceID, i.ID, actor)
	if err != nil {
		return nil, err
	}
	return view, tx.Commit(ctx)
}
