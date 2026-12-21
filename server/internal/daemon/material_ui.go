package daemon

import (
	"fmt"
	"strings"
)

type materialFile struct{ Path, SHA256 string }
type materialModule struct{ ModuleID, DesignRef, FrameRef, NodesRef, PromptRef string }
type materialUI struct {
	Status, State, DecisionRef, FigmaKey, FigmaVersion, Revision string
	Path, SHA256                                                 string
	Required                                                     bool
	Files                                                        []materialFile
	Modules                                                      []materialModule
}

// A selection URL is not evidence of a downloaded design. Every reference
// must resolve to a distinct, verified asset inside this material revision.
func (ui materialUI) verify(prefix string, local bool, check func(string, string) error) error {
	if ui.Status == "not-applicable" && !ui.Required && ui.Path == "" && len(ui.Modules) == 0 && len(ui.Files) == 0 {
		if local || ui.State == "none" && len(ui.DecisionRef) == 64 && demandHex.MatchString(ui.DecisionRef) {
			return nil
		}
		return errRun
	}
	if ui.State != "ready" || ui.Status != "needs-verification" || !ui.Required || ui.Path != prefix+"ui.json" || check(ui.Path, ui.SHA256) != nil || ui.FigmaKey == "" || ui.FigmaVersion == "" || ui.Revision == "" || len(ui.Modules) == 0 {
		return errRun
	}
	expected := map[string]bool{prefix + "ui/index.md": true}
	ids := map[string]bool{}
	for i, module := range ui.Modules {
		if strings.TrimSpace(module.ModuleID) == "" || ids[module.ModuleID] {
			return errRun
		}
		ids[module.ModuleID] = true
		dir := fmt.Sprintf("%sui/module-%d/", prefix, i+1)
		for name, path := range map[string]string{"preview.png": module.DesignRef, "frame.png": module.FrameRef, "prompt.md": module.PromptRef, "nodes.json": module.NodesRef} {
			if dir+name != path {
				return errRun
			}
			expected[path] = true
		}
	}
	for _, file := range ui.Files {
		if !expected[file.Path] || check(file.Path, file.SHA256) != nil {
			return errRun
		}
		delete(expected, file.Path)
	}
	if len(expected) > 0 {
		return errRun
	}
	return nil
}
