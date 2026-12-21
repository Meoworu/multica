package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The existing slash picker only exposes enabled agent skills. Capture those
// edges for all participating roles, including locally created roles, before
// any later edits to the live junctions.
const resourceScope = `
WITH squads AS (
 SELECT id,leader_id FROM squad WHERE workspace_id=$1 AND id IN ($2,$3)
), agents AS (
 SELECT $4::uuid AS id UNION SELECT $5::uuid UNION SELECT leader_id FROM squads
 UNION SELECT m.member_id FROM squad_member m JOIN squads s ON s.id=m.squad_id WHERE m.member_type='agent'
), edges AS (
 SELECT l.agent_id,l.skill_id FROM agent_skill l JOIN agents a ON a.id=l.agent_id
 JOIN resource_binding b ON b.workspace_id=$1 AND b.kind='skill' AND b.object_id=l.skill_id AND NOT b.withdrawn
 WHERE l.enabled
), selected AS (
 SELECT b.subscription_id FROM resource_binding b WHERE b.workspace_id=$1 AND NOT b.withdrawn AND (
   (kind='agent' AND object_id IN (SELECT id FROM agents))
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
	var cycle, squad, agent pgtype.UUID
	switch issue.AssigneeType.String {
	case "squad":
		squad = issue.AssigneeID
	case "agent":
		agent = issue.AssigneeID
	}
	var subs []pgtype.UUID
	var links []byte
	ws := issue.WorkspaceID
	if err := tx.QueryRow(ctx, resourceScope, ws, squad, task.SquadID, agent, task.AgentID).Scan(&subs, &links); err != nil {
		return cycle, err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO resource_cycle(workspace_id,issue_id,generation,skill_links)
 VALUES($1,$2,$3,$4) RETURNING id`, ws, issue.ID, generation, links).Scan(&cycle); err != nil {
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
	if err := tx.QueryRow(ctx, `SELECT assignee_type,assignee_id,
 status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=i.workspace_id AND s.key=i.status AND s.category IN ('done','closed'))
 FROM issue i WHERE i.workspace_id=$1 AND i.id=$2 FOR NO KEY UPDATE OF i NOWAIT`, ws, issue.ID).Scan(&issue.AssigneeType, &issue.AssigneeID, &terminal); err != nil {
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
	if prev.Status == next.Status || os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return nil
	}
	var reopened bool
	var generation int64
	err := tx.QueryRow(ctx, `SELECT
 ($2 IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status WHERE workspace_id=$1 AND key=$2 AND category IN ('done','closed')))
 AND $3 NOT IN ('done','cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status WHERE workspace_id=$1 AND key=$3 AND category IN ('done','closed')),
 COALESCE((SELECT max(generation) FROM resource_cycle WHERE workspace_id=$1 AND issue_id=$4),0)+1`,
		next.WorkspaceID, prev.Status, next.Status, next.ID).Scan(&reopened, &generation)
	if err != nil || !reopened {
		return err
	}
	_, err = startResourceCycle(ctx, tx, next, db.AgentTaskQueue{}, generation)
	return err
}

type TaskResources struct {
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
