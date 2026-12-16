package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

var demandEntrypoints = map[string]string{
	"materials": "fe-pmo", "specify": "specify", "plan": "plan", "tasks": "tasks",
	"implement": "implement", "sync_docs": "fe-sync-docs", "changed_lines": "implement", "review": "review-gate-review", "manual": "fe-manual-delivery", "automation": "fe-ui-case-session", "deliver": "implement",
}

// Only the pinned bundle enters the isolated host. No provider configuration,
// tokens or worktree selection from the task may replace the trusted launch.
func (w *demandWorkspace) guardedCall(ctx context.Context, t Task, env map[string]string, launch demandMember) (map[string]any, error) {
	if launch == nil || t.Agent == nil {
		return nil, execenv.ErrDemandGuard
	}
	name := "gflight-speckit-" + demandEntrypoints[t.Demand.Phase]
	temp, e := os.MkdirTemp(w.home(), "phase-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(temp) // private, daemon-created launch material only
	cfg := execenv.PrepareParams{LocalWorkDir: w.Tree, TaskID: t.ID, WorkspaceID: t.WorkspaceID}
	var pinned []SkillData
	for _, skill := range t.Agent.Skills {
		if skill.SnapshotID != w.Snapshot {
			continue
		}
		if !validateSkillBundle(skillRefFromBundle(skill), skill) || !strings.HasPrefix(skill.Name, "gflight-speckit-") || filepath.Base(skill.Name) != skill.Name {
			return nil, errOwnership
		}
		dir := filepath.Join(temp, skill.Name)
		if os.Mkdir(dir, 0700) != nil {
			return nil, errOwnership
		}
		if os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill.Content), 0400) != nil {
			return nil, errOwnership
		}
		for _, f := range skill.Files {
			p := filepath.Join(dir, f.Path)
			if os.MkdirAll(filepath.Dir(p), 0700) != nil || os.WriteFile(p, []byte(f.rawContent()), 0400) != nil {
				return nil, errOwnership
			}
		}
		if skill.Name == name {
			env["SKILL_ROOT"] = dir
		}
		pinned = append(pinned, skill)
	}
	if env["SKILL_ROOT"] == "" {
		return nil, errors.New("snapshot_unavailable")
	}
	objects, e := demandDir(filepath.Join(w.home(), "objects"))
	if e != nil {
		return nil, e
	}
	env["GIT_OBJECT_DIRECTORY"] = objects
	env["GIT_ALTERNATE_OBJECT_DIRECTORIES"] = filepath.Join(w.Common, "objects")
	env["GIT_OPTIONAL_LOCKS"] = "0"
	cache, e := demandDir(filepath.Join(w.home(), "cache"))
	if e != nil {
		return nil, e
	}
	run, e := os.MkdirTemp(cache, "phase-")
	if e != nil {
		return nil, e
	}
	env["XDG_CACHE_HOME"] = run
	if demandSave(filepath.Join(w.home(), filepath.Base(run)+".intent.json"), map[string]string{"dir": filepath.Base(run), "task": t.ID}) != nil {
		return nil, errOwnership
	}
	safe := Task{ID: t.ID, AgentID: t.AgentID, IssueID: t.IssueID, WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, Demand: t.Demand, demandTree: w.Tree, Agent: &AgentData{Name: t.Agent.Name, Instructions: t.Agent.Instructions, Skills: pinned}}
	result, err := launch(ctx, safe, cfg.LocalWorkDir, env)
	files, e := demandFiles(run)
	if e != nil {
		return nil, e
	}
	if demandSave(filepath.Join(w.home(), filepath.Base(run)+".json"), files) != nil {
		return nil, errOwnership
	}
	return result, err
}
