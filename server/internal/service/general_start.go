package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

var generalSkills = map[string][]string{
	"general-coordinator": {},
	"general-product":     {"clarify", "specify"},
	"general-planning":    {"analyze", "plan", "tasks"},
	"general-developer":   {"implement"},
	"general-review":      {"review-gate-review"},
}

func validGeneralSkills(key string, skills []string) bool {
	expected, ok := generalSkills[key]
	if !ok || len(expected) != len(skills) {
		return false
	}
	sorted := slices.Sorted(slices.Values(skills))
	for j, name := range expected {
		if sorted[j] != "gflight-speckit-general-"+name {
			return false
		}
	}
	return true
}

func validGeneralSquad(s ResourceSquad, agents []ResourceAgent) bool {
	if s.Handoff != "direct" || s.Workflow != "" || s.Leader != "general-coordinator" || len(s.Members) != len(generalSkills) {
		return false
	}
	for _, m := range s.Members {
		if (m.Role == "leader") != (m.Key == s.Leader) {
			return false
		}
		if !slices.ContainsFunc(agents, func(a ResourceAgent) bool { return a.Key == m.Key && validGeneralSkills(a.Key, a.Skills) }) {
			return false
		}
	}
	return true
}

// Resolve roles by subscription and object identity, never by display name.
func (d *demandRecord) generalAgent(ctx context.Context, tx pgx.Tx, role string) (db.Agent, error) {
	var agent db.Agent
	rows, e := tx.Query(ctx, `SELECT b.package_key,b.object_id, s.leader_id=b.object_id,
 ARRAY(SELECT coalesce(k.package_key,'') FROM agent_skill l LEFT JOIN resource_binding k
 ON k.workspace_id=b.workspace_id AND k.subscription_id=b.subscription_id AND k.object_id=l.skill_id AND k.kind='skill' AND NOT k.withdrawn
 WHERE l.agent_id=b.object_id AND l.enabled)
 FROM resource_binding w JOIN squad s ON s.workspace_id=w.workspace_id AND s.id=w.object_id AND s.archived_at IS NULL
 JOIN squad_member sm ON sm.squad_id=s.id AND sm.member_type='agent'
 JOIN resource_binding b ON b.object_id=sm.member_id AND b.workspace_id=w.workspace_id AND b.subscription_id=w.subscription_id AND b.kind='agent' AND NOT b.withdrawn
 WHERE w.workspace_id=$1 AND w.subscription_id=$2 AND w.kind='squad' AND w.package_key=$3 AND NOT w.withdrawn AND w.object_id=$4 AND s.handoff_mode='direct'
 AND (SELECT count(*) FROM squad_member WHERE squad_id=s.id)=5`, d.WorkspaceID, d.SubscriptionID, generalKey, d.State.Squad)
	if e != nil {
		return agent, e
	}
	defer rows.Close()
	found := map[string]pgtype.UUID{}
	for rows.Next() {
		var key string
		var id pgtype.UUID
		var leader bool
		var skills []string
		if e = rows.Scan(&key, &id, &leader, &skills); e != nil {
			return agent, e
		}
		if leader != (key == "general-coordinator") || !validGeneralSkills(key, skills) || found[key].Valid {
			return agent, ErrDemandForbidden
		}
		found[key] = id
	}
	if e = rows.Err(); e != nil {
		return agent, e
	}
	if len(found) != len(generalSkills) || !found[role].Valid {
		return agent, ErrDemandForbidden
	}
	q := db.New(tx)
	agent, e = q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: found[role], WorkspaceID: d.WorkspaceID})
	if e != nil || agent.ArchivedAt.Valid || !CanMemberInvokeAgent(ctx, q, agent, d.ActorID, d.WorkspaceID) {
		return agent, ErrDemandForbidden
	}
	return agent, nil
}

func (s *TaskService) GeneralEntry(ctx context.Context, i db.Issue, actor pgtype.UUID) (map[string]any, error) {
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	sid := assignedSquad(i)
	ret := map[string]any{"entry": "", "squad_id": util.UUIDToString(sid), "available": false}
	var key string
	d := &demandRecord{WorkspaceID: i.WorkspaceID, ActorID: actor}
	d.State.Squad = sid
	e = tx.QueryRow(ctx, `SELECT package_key,subscription_id FROM resource_binding WHERE workspace_id=$1 AND object_id=$2 AND kind='squad' AND NOT withdrawn`, i.WorkspaceID, sid).Scan(&key, &d.SubscriptionID)
	if errors.Is(e, pgx.ErrNoRows) {
		return ret, nil
	}
	if e != nil {
		return nil, e
	}
	switch key {
	case generalKey:
		ret["entry"] = "general"
		if _, e = d.generalAgent(ctx, tx, "general-product"); e != nil || !i.ProjectID.Valid {
			ret["reason"] = "general_unavailable"
		} else {
			ret["available"] = true
		}
	case "gflight-international-frontend":
		ret["entry"] = "direct"
		ret["available"] = true
	}
	return ret, nil
}

func startGeneral(ctx context.Context, tx pgx.Tx, i db.Issue, actor pgtype.UUID, r DemandRequest) (*demandRecord, error) {
	sid := assignedSquad(i)
	if !sid.Valid || r.SquadID != util.UUIDToString(sid) || !i.ProjectID.Valid || r.Development != nil || !demandPMO.MatchString(strings.TrimSpace(r.PMO)) {
		return nil, ErrDemandInvalid
	}
	requirement := materialRequirement(i.Title, i.Description.String)
	if r.RequirementText != nil && strings.TrimSpace(*r.RequirementText) != "" {
		if !safeDemandText(*r.RequirementText) {
			return nil, ErrDemandInvalid
		}
		requirement = strings.TrimSpace(requirement + "\n\n" + *r.RequirementText)
	}
	if requirement == "" || !materialRequirementText(requirement) {
		return nil, fmt.Errorf("%w: 请在任务描述或需求内容中填写具体要实现的需求", ErrDemandInvalid)
	}
	d := &demandRecord{ID: dbid.NewV7(), WorkspaceID: i.WorkspaceID, IssueID: i.ID, ProjectID: i.ProjectID, ActorID: actor, RunID: dbid.NewV7(), PMO: strings.TrimSpace(r.PMO), RequestedBranch: strings.TrimSpace(r.Branch), Owner: "squad", WorkflowVersion: generalVersion, Round: 1, Revision: 1, FeatureRel: "specs/general-" + util.UUIDToString(i.ID)}
	d.State.General = &generalState{RequirementText: requirement}
	d.State.Squad = sid
	d.generalNext("product")
	var e error
	d.Branch, e = generalBranch(d.PMO, d.RequestedBranch, util.UUIDToString(i.ID))
	if e != nil {
		return nil, e
	}
	if e = tx.QueryRow(ctx, `SELECT subscription_id FROM resource_binding WHERE workspace_id=$1 AND object_id=$2 AND package_key=$3 AND kind='squad' AND NOT withdrawn`, i.WorkspaceID, sid, generalKey).Scan(&d.SubscriptionID); e != nil {
		return nil, ErrDemandForbidden
	}
	agent, e := d.generalAgent(ctx, tx, "general-product")
	if e != nil {
		return nil, e
	}
	rows, e := tx.Query(ctx, `SELECT pr.id,ar.daemon_id FROM project_resource pr JOIN agent_runtime ar ON ar.workspace_id=pr.workspace_id AND ar.id=$3 AND ar.daemon_id=pr.resource_ref->>'daemon_id'
 WHERE pr.workspace_id=$1 AND pr.project_id=$2 AND pr.resource_type='local_directory' AND coalesce(pr.resource_ref->>'execution_mode','') IN ('','in_place') AND ($4::text='' OR pr.id::text=$4)`, i.WorkspaceID, i.ProjectID, agent.RuntimeID, r.ResourceID)
	if e != nil {
		return nil, e
	}
	_, e = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (bool, error) { return true, row.Scan(&d.ResourceID, &d.DaemonID) })
	if errors.Is(e, pgx.ErrTooManyRows) {
		return nil, ErrDemandConflict
	}
	if e != nil {
		return nil, ErrDemandForbidden
	}
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "general-"+util.UUIDToString(d.ResourceID)); e != nil {
		return nil, e
	}
	var busy bool
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM demand_workspace WHERE workspace_id=$1 AND status<>'released' AND (resource_id=$2 OR issue_id=$3))`, d.WorkspaceID, d.ResourceID, d.IssueID).Scan(&busy); e != nil {
		return nil, e
	}
	if busy {
		return nil, ErrDemandConflict
	}
	_, e = tx.Exec(ctx, `INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,requested_branch,branch,owner,run_id,feature_rel,state)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'squad',$13,$14,$15)`, d.ID, d.WorkspaceID, d.IssueID, d.ProjectID, d.ActorID, d.ResourceID, d.DaemonID, d.SubscriptionID, generalVersion, d.PMO, d.RequestedBranch, d.Branch, d.RunID, d.FeatureRel, d.State)
	return d, e
}

// An assignment selects the team. Only the explicit start action creates a
// development session with the member's branch and reporting preferences.
func (s *IssueService) requiresGeneralStart(ctx context.Context, i db.Issue) bool {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || s.TxStarter == nil || !assignedSquad(i).Valid {
		return false
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return true
	}
	defer tx.Rollback(ctx)
	var managed bool
	e = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM resource_binding WHERE workspace_id=$1 AND kind='squad' AND object_id=$2 AND package_key=$3 AND NOT withdrawn)`, i.WorkspaceID, i.AssigneeID, generalKey).Scan(&managed)
	return e != nil || managed
}
