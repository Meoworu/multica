package service

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type ResourceAgent struct {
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

// SupportsMaterialConfirmation only trusts an explicit versioned declaration.
func (s ResourceSquad) SupportsInteraction() bool {
	return s.SupportsMaterialConfirmation() && slices.Contains(s.RequiredCapabilities, protocol.InteractionCapability)
}
func (s ResourceSquad) SupportsMaterialConfirmation() bool {
	return s.Key == "gflight-international-frontend" && s.MaterialInputVersion == protocol.MaterialsInputVersion && slices.Contains(s.RequiredCapabilities, protocol.MaterialsCapability)
}

type ResourceWorkflow struct {
	ReportingMode                     string   `json:"reporting_mode"`
	RequiredCapabilities              []string `json:"required_capabilities"`
	PreviewOnly                       bool     `json:"preview_only"`
	MaxReviewRounds                   int      `json:"max_review_rounds"`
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
	if b, ok := p.Files[string(agents)]; ok && !uniqueJSON(b, &p.Agents) {
		return agents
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
		if !validDemandWorkflow(w) {
			return ResourcePathError(path)
		}
		w.Roles = map[string]string{}
		roles := append([]string{}, w.Preparation...)
		for _, name := range []string{w.InitialDeveloper, w.Reviewer, w.Blocked.Assign, w.Blocked.Before, w.Terminal} {
			if name != "" {
				roles = append(roles, name)
			}
		}
		for _, name := range w.Pass {
			roles = append(roles, name)
		}
		for _, name := range roles {
			if names[name] == "" {
				return ResourcePathError(path)
			}
			w.Roles[name] = names[name]
		}
		p.Workflows[w.Workflow] = w
	}
	teams := map[string]bool{}
	for _, s := range p.Squads {
		if s.Key == "" || teams[s.Key] || s.Name == "" || !keys[s.Leader] || s.Workflow != "" && p.Workflows[s.Workflow].Workflow == "" {
			return squads
		}
		if s.Key == generalKey && !validGeneralSquad(s, p.Agents) {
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
