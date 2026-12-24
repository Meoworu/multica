package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/internal/agentconfig"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
)

type ResourceAgent struct {
	MaxConcurrentTasks             int32 `json:"max_concurrent_tasks,omitempty"`
	Key, Name, Instructions, Model string
	ThinkingLevel                  string `json:"thinking_level"`
	Skills                         []string
}
type ResourceMember struct {
	Key  string `json:"agent_key"`
	Role string
}
type ResourceSquad struct {
	MaterialInputVersion                           int      `json:"material_input_version,omitempty"`
	RequiredCapabilities                           []string `json:"required_capabilities,omitempty"`
	Key, Name, Description, Instructions, Workflow string
	Leader                                         string `json:"leader_key"`
	Handoff                                        string `json:"handoff_mode"`
	Members                                        []ResourceMember
}

type ResourceStep struct {
	issueworkflow.Step
	Handler   *struct{ Type, Name, ID string } `json:"handler"`
	NewStatus *struct{ Name, Category string } `json:"new_status"`
}

func (w *ResourceWorkflow) resolveSteps(names map[string]string) bool {
	if len(w.Steps) == 0 {
		return false
	}
	w.Roles = map[string]string{}
	catalog := map[string]issueworkflow.CatalogEntry{}
	for _, r := range w.Steps {
		step := r.Step
		if custom := r.NewStatus; custom != nil {
			key, err := issuestatus.ValidateKey(step.StatusKey)
			if err != nil || key != step.StatusKey || strings.TrimSpace(custom.Name) == "" || !issuestatus.IsCategory(custom.Category) {
				return false
			}
			if r.Handler != nil && (custom.Category == issuestatus.CategoryDone || custom.Category == issuestatus.CategoryClosed) {
				return false
			}
			catalog[key] = issueworkflow.CatalogEntry{Key: key, Name: custom.Name, Category: custom.Category}
		}
		if h := r.Handler; h != nil {
			key := names[h.Name]
			if h.Type != issueworkflow.HandlerAgent || key == "" || h.ID != "" {
				return false
			}
			w.Roles[h.Name] = key
			step.Handler = issueworkflow.Handler{Type: h.Type, ID: key}
		}
		if step.RouteByInstructions && (step.NextStatusKey != "" || step.BackStatusKey != "") {
			return false
		}
		w.Resolved = append(w.Resolved, issueworkflow.NormalizeHandoff(step))
		w.StatusKeys[step.StatusKey] = step.StatusKey
	}
	return issueworkflow.Validate(strings.TrimSpace(w.Name), "", w.Resolved, false, catalog) == nil
}

type ResourceWorkflow struct {
	Preserved                         *ResourceObject      `json:"-"`
	Steps                             []ResourceStep       `json:"steps"`
	Resolved                          []issueworkflow.Step `json:"-"`
	StatusKeys                        map[string]string    `json:"-"`
	ReportingMode                     string               `json:"reporting_mode"`
	RequiredCapabilities              []string             `json:"required_capabilities"`
	PreviewOnly                       bool                 `json:"preview_only"`
	MaxReviewRounds                   int                  `json:"max_review_rounds"`
	Workflow, Version, Name, Reviewer string
	Preparation                       []string
	InitialDeveloper                  string `json:"initial_developer"`
	Blocked                           struct {
		After  int
		Assign string
		Before string `json:"before_threshold"`
	} `json:"on_blocked"`
	Pass       map[string]string `json:"on_pass"`
	Terminal   string            `json:"on_terminal"`
	Definition json.RawMessage   `json:"-"`
	Roles      map[string]string `json:"-"`
}

func (p *ResourcePackage) resolveBindings() error {
	const agents = ResourcePathError("agents.json")
	const squads = ResourcePathError("squads.json")
	if b, ok := p.Files[string(agents)]; ok {
		var entries []struct {
			ResourceAgent
			Limit json.RawMessage `json:"max_concurrent_tasks"`
		}
		if !uniqueJSON(b, &entries) {
			return agents
		}
		for _, entry := range entries {
			a := entry.ResourceAgent
			if entry.Limit != nil {
				var limit int32
				if json.Unmarshal(entry.Limit, &limit) == nil && agentconfig.IsValidMaxConcurrentTasks(limit) {
					a.MaxConcurrentTasks = limit
				} else {
					p.Warnings = append(p.Warnings, fmt.Sprintf("%s: ignored max_concurrent_tasks (expected integer %d–%d)", a.Key, agentconfig.MinMaxConcurrentTasks, agentconfig.MaxMaxConcurrentTasks))
				}
			}
			p.Agents = append(p.Agents, a)
		}
	}
	if b, ok := p.Files[string(squads)]; ok && !uniqueJSON(b, &p.Squads) {
		return squads
	}
	keys, names := map[string]bool{}, map[string]string{}
	for _, a := range p.Agents {
		if a.Key == "" || a.Name == "" || keys[a.Key] || names[a.Name] != "" {
			return agents
		}
		keys[a.Key] = true
		names[a.Name] = a.Key
		seen := map[string]bool{}
		for _, s := range a.Skills {
			if _, ok := p.Skills[s]; !ok || seen[s] {
				return agents
			}
			seen[s] = true
		}
	}
	for path, b := range p.Files {
		if !strings.HasPrefix(path, "workflows/") {
			continue
		}
		var w ResourceWorkflow
		if !strings.HasSuffix(path, ".json") || !uniqueJSON(b, &w) || w.Workflow == "" || w.Version == "" || p.Workflows[w.Workflow].Workflow != "" {
			return ResourcePathError(path)
		}
		w.Definition = b
		w.StatusKeys = map[string]string{}
		if path != "workflows/"+w.Workflow+".json" || !w.resolveSteps(names) {
			return ResourcePathError(path)
		}
		p.Workflows[w.Workflow] = w
	}
	teams := map[string]bool{}
	for _, s := range p.Squads {
		if s.Key == "" || teams[s.Key] || s.Name == "" || !keys[s.Leader] || s.Workflow != "" && p.Workflows[s.Workflow].Workflow == "" {
			return squads
		}
		teams[s.Key] = true
		members := map[string]bool{}
		for _, m := range s.Members {
			if !keys[m.Key] || members[m.Key] {
				return squads
			}
			members[m.Key] = true
		}
		members[s.Leader] = true
		for _, key := range p.Workflows[s.Workflow].Roles {
			if !members[key] {
				return squads
			}
		}
	}
	if len(p.Skills)+len(p.Agents)+len(p.Squads)+len(p.Workflows) == 0 {
		return ResourcePathError("manifest.json")
	}
	return nil
}
