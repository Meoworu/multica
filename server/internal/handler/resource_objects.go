package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) resourceRuntimes(r *http.Request, ws pgtype.UUID, p *service.ResourcePackage) ([]db.AgentRuntime, error) {
	member, err := h.getWorkspaceMember(r.Context(), requestUserID(r), uuidToString(ws))
	if err != nil {
		return nil, err
	}
	rows, err := h.Queries.ListAgentRuntimes(r.Context(), ws)
	if err != nil {
		return nil, err
	}
	var eligible []db.AgentRuntime
runtimes:
	for _, rt := range rows {
		if rt.RuntimeMode != "local" || (rt.Provider != "codex" && rt.Provider != "claude") || !h.canUseRuntimeForAgent(r, member, rt) {
			continue
		}
		for _, a := range p.Agents {
			if !agent.IsKnownThinkingValue(rt.Provider, a.ThinkingLevel) {
				continue runtimes
			}
		}
		eligible = append(eligible, rt)
	}
	return eligible, nil
}

func resourceText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func (h *Handler) createResourceAgent(ctx context.Context, q *db.Queries, ws, user pgtype.UUID, rt db.AgentRuntime, a service.ResourceAgent) (pgtype.UUID, error) {
	visibility := "workspace"
	perm, _, err := parsePermissionInput(ws, nil, nil, false, false, &visibility)
	if err != nil {
		return pgtype.UUID{}, err
	}
	params := db.CreateAgentParams{
		WorkspaceID: ws, Name: a.Name, Instructions: a.Instructions, OwnerID: user,
		RuntimeID: rt.ID, RuntimeMode: rt.RuntimeMode, RuntimeConfig: []byte("{}"),
		Visibility: perm.legacyVisibility(), PermissionMode: perm.mode, MaxConcurrentTasks: max(1, a.MaxConcurrentTasks),
		Model: resourceText(a.Model), ThinkingLevel: resourceText(a.ThinkingLevel),
	}
	if err := h.setEmptyAgentSecrets(&params); err != nil {
		return pgtype.UUID{}, err
	}
	row, err := q.CreateAgent(ctx, params)
	if err != nil {
		return row.ID, err
	}
	return row.ID, replaceInvocationTargetsWithQueries(ctx, q, row.ID, user, perm.targets)
}

func createResourceSquad(ctx context.Context, q *db.Queries, ws, user pgtype.UUID, s service.ResourceSquad, ids map[string]pgtype.UUID) (pgtype.UUID, error) {
	row, err := q.CreateSquad(ctx, db.CreateSquadParams{WorkspaceID: ws, CreatorID: user, Name: s.Name, Description: s.Description, LeaderID: ids[s.Leader]})
	if err != nil {
		return row.ID, err
	}
	_, err = q.UpdateSquad(ctx, db.UpdateSquadParams{ID: row.ID, Instructions: resourceText(s.Instructions), HandoffMode: resourceText(s.Handoff)})
	if err != nil {
		return row.ID, err
	}
	roles := map[string]string{s.Leader: "leader"}
	for _, m := range s.Members {
		roles[m.Key] = m.Role
	}
	for key, role := range roles {
		if _, err = q.AddSquadMember(ctx, db.AddSquadMemberParams{SquadID: row.ID, MemberType: "agent", MemberID: ids[key], Role: role}); err != nil {
			return row.ID, err
		}
	}
	return row.ID, nil
}

func writeResourceFiles(ctx context.Context, q *db.Queries, id, user pgtype.UUID, files map[string][]byte, source string) error {
	for path, b := range files {
		// Non-text files remain byte-exact in the subscription snapshot.
		if path == "SKILL.md" || !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
			continue
		}
		if _, err := q.UpsertSkillFile(ctx, db.UpsertSkillFileParams{SkillID: id, Path: path, Content: string(b)}); err != nil {
			return err
		}
	}
	_, err := recordSkillVersion(ctx, q, id, skillVersionRecord{Source: source, CreatedBy: user})
	return err
}

func resourceMetadata(v any) json.RawMessage {
	// Only internal structs with validated JSON fields are passed here.
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return data
}

func (h *Handler) syncResourceObjects(ctx context.Context, tx pgx.Tx, ws, user pgtype.UUID, rt db.AgentRuntime, p *service.ResourcePackage, old []service.ResourceObject, sub pgtype.UUID, changed map[pgtype.UUID]struct{}) ([]service.ResourceObject, error) {
	if _, err := tx.Exec(ctx, "SET LOCAL multica.resource_install = 'on'"); err != nil {
		return nil, err
	}
	q := db.New(tx)
	objects := p.Objects()
	previous := map[string]service.ResourceObject{}
	oldAgents := map[string]pgtype.UUID{}
	oldSkills := map[string]pgtype.UUID{}
	for _, o := range old {
		previous[o.Kind+"/"+o.Key] = o
		if o.Kind == "agent" {
			oldAgents[o.Key] = o.ID
		}
		if o.Kind == "skill" {
			oldSkills[o.Key] = o.ID
		}
	}

	skills, agents := map[string]pgtype.UUID{}, map[string]pgtype.UUID{}
	for i := range objects {
		o := &objects[i]
		key := o.Kind + "/" + o.Key
		prev := previous[key]
		delete(previous, key)
		if o.Kind == "workflow" {
			o.ID = prev.ID
			o.Description = prev.Description
			if local := p.Workflows[o.Key].Preserved; local != nil {
				o.Name = local.Name
				o.Steps = local.Steps
				o.StatusKeys = local.StatusKeys
				continue
			}
			if err := h.installResourceWorkflow(ctx, q, ws, user, o, p.Workflows[o.Key], agents); err != nil {
				return nil, err
			}
			continue
		}
		if prev.ID.Valid {
			o.ID = prev.ID
			if err := syncExistingResource(ctx, tx, ws, user, p, *o, prev, skills, agents, oldSkills, oldAgents, changed); err != nil {
				return nil, err
			}
			if o.Kind == "skill" {
				skills[o.Key] = o.ID
			}
			if o.Kind == "agent" {
				agents[o.Key] = o.ID
			}
			continue
		}
		switch o.Kind {
		case "skill":
			files := p.SkillFiles(o.Key)
			row, err := q.CreateSkill(ctx, db.CreateSkillParams{WorkspaceID: ws, Name: o.Name, Description: p.Skills[o.Key], Content: string(files["SKILL.md"]), Config: []byte(`{"resource_subscription":true}`), CreatedBy: user})
			if err != nil {
				return nil, err
			}
			if err = writeResourceFiles(ctx, q, row.ID, user, files, skillVersionSourceImport); err != nil {
				return nil, err
			}
			o.ID = row.ID
			skills[o.Key] = row.ID
		case "agent":
			var a service.ResourceAgent
			if err := json.Unmarshal(o.Value, &a); err != nil {
				return nil, err
			}
			id, err := h.createResourceAgent(ctx, q, ws, user, rt, a)
			if err != nil {
				return nil, err
			}
			for _, key := range a.Skills {
				if err = q.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: id, SkillID: skills[key]}); err != nil {
					return nil, err
				}
			}
			o.ID = id
			agents[o.Key] = id
		case "squad":
			var s service.ResourceSquad
			if err := json.Unmarshal(o.Value, &s); err != nil {
				return nil, err
			}
			id, err := createResourceSquad(ctx, q, ws, user, s, agents)
			if err != nil {
				return nil, err
			}
			o.ID = id
		}
	}
	for _, o := range previous {
		if _, err := tx.Exec(ctx, `UPDATE resource_binding SET withdrawn=true WHERE workspace_id=$1 AND subscription_id=$2 AND kind=$3 AND object_id=$4`, ws, sub, o.Kind, o.ID); err != nil {
			return nil, err
		}
	}
	return objects, nil
}

func syncExistingResource(ctx context.Context, tx pgx.Tx, ws, user pgtype.UUID, p *service.ResourcePackage, o, prev service.ResourceObject, skills, agents, oldSkills, oldAgents map[string]pgtype.UUID, changed map[pgtype.UUID]struct{}) error {
	q := db.New(tx)
	switch o.Kind {
	case "skill":
		files := p.SkillFiles(o.Key)
		_, err := tx.Exec(ctx, `UPDATE skill SET description=$3,content=$4,revision=revision+1,updated_at=now() WHERE workspace_id=$1 AND id=$2`, ws, o.ID, p.Skills[o.Key], string(files["SKILL.md"]))
		if err != nil {
			return err
		}
		for _, path := range prev.Files {
			b, keep := files[path]
			if path != "SKILL.md" && (!keep || !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0) {
				if _, err = tx.Exec(ctx, "DELETE FROM skill_file WHERE skill_id=$1 AND path=$2", o.ID, path); err != nil {
					return err
				}
			}
		}
		return writeResourceFiles(ctx, q, o.ID, user, files, skillVersionSourceUpdate)
	case "agent":
		var a service.ResourceAgent
		if err := json.Unmarshal(o.Value, &a); err != nil {
			return err
		}
		var before service.ResourceAgent
		if err := json.Unmarshal(prev.Value, &before); err != nil {
			return err
		}
		var runtimeID pgtype.UUID
		if err := tx.QueryRow(ctx, `UPDATE agent SET name=$3,instructions=$4,max_concurrent_tasks=$5,updated_at=now() WHERE workspace_id=$1 AND id=$2 RETURNING runtime_id`, ws, o.ID, a.Name, a.Instructions, a.MaxConcurrentTasks).Scan(&runtimeID); err != nil {
			return err
		}
		if before.MaxConcurrentTasks != a.MaxConcurrentTasks && runtimeID.Valid {
			changed[runtimeID] = struct{}{}
		}
		for _, k := range prev.Bindings {
			if !slices.Contains(a.Skills, k) {
				if _, err := tx.Exec(ctx, "DELETE FROM agent_skill WHERE agent_id=$1 AND skill_id=$2", o.ID, oldSkills[k]); err != nil {
					return err
				}
			}
		}
		for _, k := range a.Skills {
			if !slices.Contains(prev.Bindings, k) {
				if err := q.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: o.ID, SkillID: skills[k]}); err != nil {
					return err
				}
			}
		}
	case "squad":
		var s, prior service.ResourceSquad
		if err := json.Unmarshal(o.Value, &s); err != nil {
			return err
		}
		if err := json.Unmarshal(prev.Value, &prior); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE squad SET name=$3,description=$4,instructions=$5,leader_id=$6,handoff_mode=$7,updated_at=now() WHERE workspace_id=$1 AND id=$2`, ws, o.ID, s.Name, s.Description, s.Instructions, agents[s.Leader], s.Handoff); err != nil {
			return err
		}
		oldRoles := map[string]string{prior.Leader: "leader"}
		for _, m := range prior.Members {
			oldRoles[m.Key] = m.Role
		}
		roles := map[string]string{s.Leader: "leader"}
		for _, m := range s.Members {
			roles[m.Key] = m.Role
		}
		for key, role := range oldRoles {
			if updated, ok := roles[key]; !ok {
				if _, err := tx.Exec(ctx, "DELETE FROM squad_member WHERE squad_id=$1 AND member_type='agent' AND member_id=$2", o.ID, oldAgents[key]); err != nil {
					return err
				}
			} else if updated != role {
				if _, err := tx.Exec(ctx, "UPDATE squad_member SET role=$3 WHERE squad_id=$1 AND member_type='agent' AND member_id=$2", o.ID, agents[key], updated); err != nil {
					return err
				}
			}
		}
		for k, role := range roles {
			if _, ok := oldRoles[k]; !ok {
				if _, err := q.AddSquadMember(ctx, db.AddSquadMemberParams{SquadID: o.ID, MemberType: "agent", MemberID: agents[k], Role: role}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Resource writes run in the subscription admin's transaction. Resolve all
// aliases before rewriting routes, including references to later columns.
func (h *Handler) installResourceWorkflow(ctx context.Context, q *db.Queries, ws, user pgtype.UUID, o *service.ResourceObject, w service.ResourceWorkflow, agents map[string]pgtype.UUID) error {
	if err := q.LockIssueStatusCatalog(ctx, ws); err != nil {
		return err
	}
	if _, err := issueworkflow.EnsureDefault(ctx, q, ws); err != nil {
		return err
	}
	invalid := service.ResourcePathError("workflows/" + o.Key + ".json")
	var replacements []string
	for _, step := range w.Steps {
		if custom := step.NewStatus; custom != nil {
			status, _, msg, err := createWorkflowStatus(ctx, q, ws, NewWorkflowStatus{Name: custom.Name, Category: custom.Category}, true)
			if err != nil {
				return err
			}
			if msg != "" || status.Category != custom.Category {
				return invalid
			}
			o.StatusKeys[step.StatusKey] = status.Key
			replacements = append(replacements, "{{status:"+step.StatusKey+"}}", "{{status:"+status.Key+"}}")
		}
	}
	replace := strings.NewReplacer(replacements...)
	for i := range o.Steps {
		step := &o.Steps[i]
		step.StatusKey = o.StatusKeys[step.StatusKey]
		step.NextStatusKey = o.StatusKeys[step.NextStatusKey]
		step.BackStatusKey = o.StatusKeys[step.BackStatusKey]
		step.Instructions = replace.Replace(step.Instructions)
		if step.Handler.Type == issueworkflow.HandlerAgent {
			id := agents[step.Handler.ID]
			if !id.Valid {
				return invalid
			}
			step.Handler.ID = uuidToString(id)
		}
	}
	catalog, err := h.workflowStatusCatalog(ctx, q, ws)
	if err != nil {
		return err
	}
	if err := issueworkflow.Validate(o.Name, "", o.Steps, false, catalog); err != nil {
		return invalid
	}
	o.Name, _, o.Steps = issueworkflow.Normalize(o.Name, "", o.Steps)
	raw, err := issueworkflow.EncodeSteps(o.Steps)
	if err != nil {
		return err
	}
	if o.ID.Valid {
		description := ""
		if o.Description != nil {
			description = *o.Description
		}
		_, err = q.UpdateIssueWorkflow(ctx, db.UpdateIssueWorkflowParams{WorkspaceID: ws, ID: o.ID, Name: o.Name, Description: description, InitialStatusKey: issueworkflow.StartStatus, Steps: raw})
		return err
	}
	row, err := q.CreateIssueWorkflow(ctx, db.CreateIssueWorkflowParams{WorkspaceID: ws, Name: o.Name, InitialStatusKey: issueworkflow.StartStatus, Steps: raw, OwnerID: user})
	o.ID = row.ID
	return err
}
