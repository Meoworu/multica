package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The existing slash picker only exposes enabled agent skills. Capture those
// edges for all participating roles, including locally created roles, before
// any later edits to the live junctions.
const resourceScope = `
WITH workflow_squads AS (
 SELECT sq.object_id FROM resource_binding wf
 JOIN resource_binding sq ON sq.workspace_id=wf.workspace_id AND sq.subscription_id=wf.subscription_id
 WHERE wf.workspace_id=$1 AND wf.kind='workflow' AND wf.object_id=$6 AND NOT wf.withdrawn
 AND sq.kind='squad' AND NOT sq.withdrawn AND sq.upstream->'value'->>'Workflow'=wf.package_key
), squads AS (
 SELECT id,leader_id FROM squad WHERE workspace_id=$1 AND (id IN ($2,$3) OR id IN (SELECT object_id FROM workflow_squads))
), agents AS (
 SELECT $4::uuid AS id UNION SELECT $5::uuid UNION SELECT leader_id FROM squads
 UNION SELECT (step->'handler'->>'id')::uuid
 FROM issue_workflow w CROSS JOIN LATERAL jsonb_array_elements(w.steps) step
 WHERE w.workspace_id=$1 AND w.id=$6 AND step->'handler'->>'type'='agent'
 UNION SELECT m.member_id FROM squad_member m JOIN squads s ON s.id=m.squad_id WHERE m.member_type='agent'
), edges AS (
 SELECT l.agent_id,l.skill_id FROM agent_skill l JOIN agents a ON a.id=l.agent_id
 JOIN resource_binding b ON b.workspace_id=$1 AND b.kind='skill' AND b.object_id=l.skill_id AND NOT b.withdrawn
 WHERE l.enabled
), selected AS (
 SELECT b.subscription_id FROM resource_binding b WHERE b.workspace_id=$1 AND NOT b.withdrawn AND (
   (kind='workflow' AND object_id=$6) OR (kind='agent' AND object_id IN (SELECT id FROM agents))
   OR (kind='skill' AND object_id IN (SELECT skill_id FROM edges))
   OR (kind='squad' AND object_id IN (SELECT id FROM squads)))
)
SELECT ARRAY(SELECT id FROM resource_subscription WHERE workspace_id=$1 AND id IN (SELECT subscription_id FROM selected)
             ORDER BY id FOR NO KEY UPDATE NOWAIT),
 COALESCE((SELECT jsonb_object_agg(agent_id::text,skills) FROM (
   SELECT agent_id,jsonb_agg(skill_id) skills FROM edges GROUP BY agent_id
 ) link), '{}'::jsonb)`

var errResourcePinUnavailable = errors.New("subscription resources unavailable")

func startResourceCycle(ctx context.Context, tx pgx.Tx, issue db.Issue, task db.AgentTaskQueue, generation int64) (pgtype.UUID, error) {
	workflow, err := managedProjectWorkflow(ctx, tx, issue)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return bindCycleResources(ctx, tx, issue, task, generation, pgtype.UUID{}, workflow)
}

// A prior ordinary claim can leave an empty cycle. Reuse that cycle rather
// than orphaning its execution records or starting another generation.
func bindCycleResources(ctx context.Context, tx pgx.Tx, issue db.Issue, task db.AgentTaskQueue, generation int64, cycle, workflow pgtype.UUID) (pgtype.UUID, error) {
	var squad, agent pgtype.UUID
	switch issue.AssigneeType.String {
	case "squad":
		squad = issue.AssigneeID
	case "agent":
		agent = issue.AssigneeID
	}
	var subs []pgtype.UUID
	var links []byte
	ws := issue.WorkspaceID
	if err := tx.QueryRow(ctx, resourceScope, ws, squad, task.SquadID, agent, task.AgentID, workflow).Scan(&subs, &links); err != nil {
		return cycle, err
	}
	if cycle.Valid {
		if err := tx.QueryRow(ctx, `UPDATE resource_cycle c SET workflow_id=$3,skill_links=$4
 WHERE c.workspace_id=$1 AND c.id=$2 AND c.workflow_id IS NULL AND c.closed_at IS NULL
 AND NOT EXISTS (SELECT FROM resource_pin p WHERE p.workspace_id=c.workspace_id AND p.cycle_id=c.id)
 RETURNING c.id`, ws, cycle, workflow, links).Scan(&cycle); err != nil {
			return cycle, err
		}
	} else if err := tx.QueryRow(ctx, `INSERT INTO resource_cycle(workspace_id,issue_id,generation,skill_links,workflow_id)
 VALUES($1,$2,$3,$4,$5) RETURNING id`, ws, issue.ID, generation, links, workflow).Scan(&cycle); err != nil {
		return cycle, err
	}
	for _, sub := range subs {
		snapshot, err := RefreshResourceSnapshot(ctx, tx, ws, sub)
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errInvalidResourceSnapshot) {
			target := util.UUIDToString(sub)
			var binding ResourceBindingError
			if errors.As(err, &binding) {
				target += " (" + string(binding) + ")"
			}
			return cycle, fmt.Errorf("%w for %s: restore missing, renamed or archived resources and retry", errResourcePinUnavailable, target)
		}
		if err != nil {
			return cycle, err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO resource_pin(workspace_id,cycle_id,subscription_id,snapshot_id,effective_sha256)
 SELECT workspace_id,$2,subscription_id,id,effective_sha256 FROM resource_snapshot WHERE workspace_id=$1 AND subscription_id=$3 AND id=$4`, ws, cycle, sub, snapshot)
		if err != nil {
			return cycle, err
		}
		if tag.RowsAffected() != 1 {
			return cycle, pgx.ErrNoRows
		}
	}
	if len(subs) > 0 {
		tryCollectResourceSnapshots(ctx, tx, ws)
	}
	return cycle, nil
}

func PinTaskResources(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, task db.AgentTaskQueue) error {
	if !task.IssueID.Valid || os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return nil
	}
	if tx == nil {
		return errors.New("resource claim requires a transaction")
	}
	// The claim already owns the agent and task. Do not wait on a concurrent
	// issue edit that may be stopping that same task.
	var issue db.Issue
	issue.WorkspaceID, issue.ID = ws, task.IssueID
	var terminal bool
	if err := tx.QueryRow(ctx, `SELECT assignee_type,assignee_id,project_id,
 status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=i.workspace_id AND s.key=i.status AND s.category IN ('done','closed'))
 FROM issue i WHERE i.workspace_id=$1 AND i.id=$2 FOR NO KEY UPDATE OF i NOWAIT`, ws, issue.ID).Scan(&issue.AssigneeType, &issue.AssigneeID, &issue.ProjectID, &terminal); err != nil {
		return err
	}
	if terminal {
		return nil
	}
	var cycle pgtype.UUID
	var generation int64
	var closed bool
	err := tx.QueryRow(ctx, `SELECT id,generation,closed_at IS NOT NULL FROM resource_cycle WHERE workspace_id=$1 AND issue_id=$2 ORDER BY generation DESC LIMIT 1`, ws, issue.ID).Scan(&cycle, &generation, &closed)
	if errors.Is(err, pgx.ErrNoRows) {
		// Roll back partial pins independently of the claimed queue row.
		err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			var pinErr error
			cycle, pinErr = startResourceCycle(ctx, sp, issue, task, 1)
			return pinErr
		})
	}
	if err != nil {
		return err
	}
	if closed {
		// Do not block unrelated follow-ups on closed issues. Managed roles
		// will fail closed in TaskResources until the issue is reopened.
		return nil
	}
	tag, err := tx.Exec(ctx, `INSERT INTO resource_execution(workspace_id,task_id,cycle_id) VALUES($1,$2,$3)
 ON CONFLICT(workspace_id,task_id) DO UPDATE SET cycle_id=EXCLUDED.cycle_id WHERE resource_execution.cycle_id=EXCLUDED.cycle_id`, ws, task.ID, cycle)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("execution belongs to a previous issue cycle")
	}
	return err
}

func ReopenResourceCycle(ctx context.Context, tx pgx.Tx, prev, next db.Issue) error {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return nil
	}
	if prev.Status == next.Status && prev.AssigneeID == next.AssigneeID && prev.ProjectID == next.ProjectID {
		return nil
	}
	var reopened bool
	var generation int64
	err := tx.QueryRow(ctx, `SELECT
 ($2 IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status WHERE workspace_id=$1 AND key=$2 AND category IN ('done','closed')))
 AND $3 NOT IN ('done','cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status WHERE workspace_id=$1 AND key=$3 AND category IN ('done','closed')),
 COALESCE((SELECT max(generation) FROM resource_cycle WHERE workspace_id=$1 AND issue_id=$4),0)+1`,
		next.WorkspaceID, prev.Status, next.Status, next.ID).Scan(&reopened, &generation)
	if err != nil {
		return err
	}
	if !reopened {
		return pinSelectedWorkflow(ctx, tx, next)
	}
	_, err = startResourceCycle(ctx, tx, next, db.AgentTaskQueue{}, generation)
	return err
}

type TaskResources struct {
	Checkout            *protocol.WorkflowCheckout
	ManagedWithoutIssue bool
	Agent               *ResourceAgent
	Squad               *ResourceSquad
	Roles               map[string]ResourceObject
	Skills              []AgentSkillData
	Changed             bool
}

var ErrResourceScope = errors.New("resource is outside this issue's pinned packages; start a new issue")
var ErrResourceAccess = errors.New("resource access is no longer available")

// TaskResources reads only the server-side execution mapping. Neither a client
// snapshot ID nor the current install can select an earlier execution's bytes.
func (s *TaskService) TaskResources(ctx context.Context, ws pgtype.UUID, task db.AgentTaskQueue) (TaskResources, error) {
	var result TaskResources
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return result, nil
	}
	q := s.Queries
	active, err := q.ActiveResourceBindings(ctx, db.ActiveResourceBindingsParams{WorkspaceID: ws, AgentID: task.AgentID, SquadID: task.SquadID})
	if err != nil {
		return result, err
	}
	// Quick-create only drafts the issue. Its first execution after creation
	// pins the package. Keep delivery authorization, but send no package skills.
	if len(active) > 0 && !task.IssueID.Valid {
		// Direct chats have no issue cycle. Validate the persisted session
		// and retain delivery authorization without exporting package skills.
		if task.ChatSessionID.Valid {
			chat, err := q.GetChatSession(ctx, task.ChatSessionID)
			if errors.Is(err, pgx.ErrNoRows) {
				return result, ErrResourceAccess
			}
			if err != nil {
				return result, err
			}
			if chat.WorkspaceID != ws || chat.AgentID != task.AgentID || !task.OriginatorUserID.Valid ||
				chat.CreatorID != task.OriginatorUserID || task.SquadID.Valid {
				return result, ErrResourceAccess
			}
			return TaskResources{ManagedWithoutIssue: true}, nil
		}
		if qc, ok := s.parseQuickCreateContext(task); ok && task.OriginatorUserID.Valid &&
			qc.WorkspaceID == util.UUIDToString(ws) && qc.RequesterID == util.UUIDToString(task.OriginatorUserID) &&
			strings.TrimSpace(qc.Prompt) != "" {
			return TaskResources{ManagedWithoutIssue: true}, nil
		}
		return result, ErrResourceScope
	}
	cycle, err := q.ReadTaskResourceCycle(ctx, db.ReadTaskResourceCycleParams{WorkspaceID: ws, TaskID: task.ID, IssueID: task.IssueID})
	if errors.Is(err, pgx.ErrNoRows) {
		if len(active) > 0 {
			return result, ErrResourceScope
		}
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if len(cycle.Checkout) > 0 && !task.IsLeaderTask {
		var checkout protocol.WorkflowCheckout
		if cycle.ClosedAt.Valid || json.Unmarshal(cycle.Checkout, &checkout) != nil || checkout.Branch == "" {
			return result, ErrResourceScope
		}
		checkout.Cycle = cycle.ID.String()
		result.Checkout = &checkout
	}
	pins, err := q.ListCyclePins(ctx, db.ListCyclePinsParams{WorkspaceID: ws, CycleID: cycle.ID})
	if err != nil {
		return result, err
	}
	if cycle.Generation > 1 {
		result.Changed, err = q.ResourceCycleChanged(ctx, db.ResourceCycleChangedParams{WorkspaceID: ws, IssueID: task.IssueID, Generation: cycle.Generation, CycleID: cycle.ID})
		if err != nil {
			return result, err
		}
	}
	if len(active) > 0 {
		pinned := map[pgtype.UUID]bool{}
		for _, p := range pins {
			pinned[p.SubscriptionID] = true
		}
		for _, b := range active {
			if !pinned[b.SubscriptionID] {
				return result, ErrResourceScope
			}
		}
	}
	if len(pins) == 0 {
		return result, nil
	}
	user := task.OriginatorUserID
	if !user.Valid {
		user = task.InitiatorUserID
	}
	if user.Valid {
		if _, err = q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: user}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return result, ErrResourceAccess
			}
			return result, err
		}
	}
	var links map[string][]pgtype.UUID
	if err = json.Unmarshal(cycle.SkillLinks, &links); err != nil {
		return result, err
	}
	selected := map[pgtype.UUID]bool{}
	for _, id := range links[util.UUIDToString(task.AgentID)] {
		selected[id] = true
	}
	for _, p := range pins {
		files, raw, err := LoadResourceSnapshot(ctx, q, ws, p.SnapshotID)
		if err != nil {
			return result, fmt.Errorf("read pinned snapshot %s: %w", util.UUIDToString(p.SnapshotID), err)
		}
		var objects []ResourceObject
		if err = json.Unmarshal(raw, &objects); err != nil {
			return result, err
		}
		roles := make(map[string]ResourceObject)
		var role *ResourceAgent
		for _, o := range objects {
			switch o.Kind {
			case "agent":
				roles[o.Key] = o
				if o.ID == task.AgentID {
					role = &ResourceAgent{}
					if err = json.Unmarshal(o.Value, role); err != nil {
						return result, err
					}
					result.Agent = role
				}
			case "squad":
				if o.ID == task.SquadID {
					result.Squad = &ResourceSquad{}
					if err = json.Unmarshal(o.Value, result.Squad); err != nil {
						return result, err
					}
					result.Roles = roles
				}
			}
		}
		for _, o := range objects {
			if o.Kind != "skill" {
				continue
			}
			if role != nil {
				for _, key := range role.Skills {
					if o.Key == key {
						selected[o.ID] = true
					}
				}
			}
			if !selected[o.ID] {
				continue
			}
			skill := AgentSkillData{ID: util.UUIDToString(o.ID), Name: o.Name, SnapshotID: util.UUIDToString(p.SnapshotID)}
			prefix := "skills/" + o.Key + "/"
			for _, path := range o.Files {
				data, ok := files[prefix+path]
				if !ok {
					return result, fmt.Errorf("missing pinned skill %s/%s; restore this snapshot and retry", o.Name, path)
				}
				if path == "SKILL.md" {
					skill.Content = string(data)
				} else {
					skill.Files = append(skill.Files, AgentSkillFileData{Path: path, Bytes: data})
				}
			}
			if strings.TrimSpace(skill.Content) == "" {
				return result, fmt.Errorf("missing %s/SKILL.md; restore this snapshot and retry", o.Name)
			}
			result.Skills = append(result.Skills, skill)
			delete(selected, o.ID)
		}
	}
	if len(selected) != 0 {
		return result, errors.New("pinned skill binding missing; restore this snapshot and retry")
	}
	for _, b := range active {
		if (b.Kind == "agent" && result.Agent == nil) || (b.Kind == "squad" && result.Squad == nil) {
			return result, ErrResourceScope
		}
	}
	return result, nil
}

// The project selection determines the workflow. A role may be shared by
// multiple workflows, so never infer a selection from the assigned agent.
func managedProjectWorkflow(ctx context.Context, tx pgx.Tx, issue db.Issue) (pgtype.UUID, error) {
	var id pgtype.UUID
	if !issue.ProjectID.Valid {
		return id, nil
	}
	err := tx.QueryRow(ctx, `SELECT b.object_id FROM resource_binding b
 JOIN project p ON p.workspace_id=b.workspace_id AND p.workflow_id=b.object_id
 JOIN resource_subscription s ON s.workspace_id=b.workspace_id AND s.id=b.subscription_id
 WHERE p.workspace_id=$1 AND p.id=$2 AND b.kind='workflow' AND NOT b.withdrawn
 AND s.removed_at IS NULL AND b.upstream ? 'steps' FOR SHARE OF p FOR NO KEY UPDATE OF s NOWAIT`, issue.WorkspaceID, issue.ProjectID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return id, nil
	}
	return id, err
}

func pinSelectedWorkflow(ctx context.Context, tx pgx.Tx, issue db.Issue) error {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || !issue.ProjectID.Valid || !issue.AssigneeID.Valid ||
		(issue.AssigneeType.String != "agent" && issue.AssigneeType.String != "squad") {
		return nil
	}
	var cycle pgtype.UUID
	var available bool
	err := tx.QueryRow(ctx, `SELECT c.id, c.workflow_id IS NULL AND c.closed_at IS NULL
 AND NOT EXISTS (SELECT FROM resource_pin p WHERE p.workspace_id=$1 AND p.cycle_id=c.id)
 AND $3 NOT IN ('done','cancelled') AND NOT EXISTS(SELECT FROM issue_status WHERE workspace_id=$1 AND key=$3 AND category IN ('done','closed'))
 FROM (SELECT 1) AS seed LEFT JOIN resource_cycle c ON c.workspace_id=$1 AND c.issue_id=$2
 ORDER BY c.generation DESC LIMIT 1`, issue.WorkspaceID, issue.ID, issue.Status).Scan(&cycle, &available)
	if err != nil || !available {
		return err
	}
	id, err := managedProjectWorkflow(ctx, tx, issue)
	if err != nil || !id.Valid {
		return err
	}
	_, err = bindCycleResources(ctx, tx, issue, db.AgentTaskQueue{}, 1, cycle, id)
	return err
}

// IssueWorkflowForRun keeps handoffs and claim briefs on the same snapshot.
// Current project permissions are still evaluated by the normal write path.
func IssueWorkflowForRun(ctx context.Context, q *db.Queries, issue db.Issue, projectID pgtype.UUID) (*issueworkflow.Definition, db.Project, error) {
	pinned, err := PinnedIssueWorkflow(ctx, q, issue)
	if err != nil {
		return nil, db.Project{}, err
	}
	if pinned == nil {
		return issueworkflow.ForProject(ctx, q, issue.WorkspaceID, projectID)
	}
	if !projectID.Valid {
		return pinned, db.Project{}, nil
	}
	project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: issue.WorkspaceID, ID: projectID})
	return pinned, project, err
}

// PinnedIssueWorkflow is also used by issue details. Do not load a replacement
// definition when the project is rebound or a subscription is withdrawn.
func PinnedIssueWorkflow(ctx context.Context, q *db.Queries, issue db.Issue) (*issueworkflow.Definition, error) {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || !issue.ID.Valid {
		return nil, nil
	}
	pin, err := q.ReadPinnedIssueWorkflow(ctx, db.ReadPinnedIssueWorkflowParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !pin.SnapshotID.Valid {
		return nil, errInvalidResourceSnapshot
	}
	row, err := q.ReadResourceSnapshot(ctx, db.ReadResourceSnapshotParams{WorkspaceID: issue.WorkspaceID, ID: pin.SnapshotID})
	if err != nil {
		return nil, err
	}
	var index struct {
		Bindings []ResourceObject `json:"bindings"`
	}
	if resourceBlobDigest(row.Resources) != pin.EffectiveSha256 || json.Unmarshal(row.Resources, &index) != nil {
		return nil, errInvalidResourceSnapshot
	}
	for _, obj := range index.Bindings {
		if obj.Kind == "workflow" && obj.ID == pin.WorkflowID && len(obj.Steps) > 0 {
			return &issueworkflow.Definition{ID: obj.ID, Name: obj.Name, Steps: obj.Steps}, nil
		}
	}
	return nil, errInvalidResourceSnapshot
}

// ErrAssignmentWorkflowChanged asks the handler to repeat its normal
// permission and assignment resolution after a concurrent package update.
var ErrAssignmentWorkflowChanged = errors.New("workflow changed during assignment")

func verifyAssignmentWorkflow(ctx context.Context, tx pgx.Tx, ws, project pgtype.UUID, expected *issueworkflow.Definition) error {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return nil
	}
	id, err := managedProjectWorkflow(ctx, tx, db.Issue{WorkspaceID: ws, ProjectID: project})
	if err != nil {
		return err
	}
	if !id.Valid {
		// The project may have been rebound away from the managed workflow.
		var wasManaged bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM resource_binding WHERE workspace_id=$1 AND object_id=$2 AND kind='workflow')", ws, expected.ID).Scan(&wasManaged); err != nil {
			return err
		}
		if wasManaged {
			return ErrAssignmentWorkflowChanged
		}
		return nil
	}
	def, _, err := issueworkflow.ForProject(ctx, db.New(tx), ws, project)
	if err != nil {
		return err
	}
	if id != expected.ID || def == nil || !reflect.DeepEqual(def.Steps, expected.Steps) {
		return ErrAssignmentWorkflowChanged
	}
	return nil
}

// The optional checkout is part of the same transaction as issue creation.
// Reopening starts a new cycle without inheriting a previous checkout.
func bindIssueCheckout(ctx context.Context, tx pgx.Tx, issue db.Issue, checkout protocol.WorkflowCheckout) error {
	if !issue.ProjectID.Valid || checkout.Project != issue.ProjectID.String() || checkout.Branch == "" || checkout.Device == "" {
		return ErrResourceAccess
	}
	raw, err := json.Marshal(checkout)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE resource_cycle SET checkout=$3
 WHERE workspace_id=$1 AND issue_id=$2 AND closed_at IS NULL AND released_at IS NULL AND generation=1`, issue.WorkspaceID, issue.ID, raw)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	cycle, err := startResourceCycle(ctx, tx, issue, db.AgentTaskQueue{}, 1)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE resource_cycle SET checkout=$3 WHERE workspace_id=$1 AND id=$2`, issue.WorkspaceID, cycle, raw)
	return err
}
