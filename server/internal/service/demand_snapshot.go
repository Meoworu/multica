package service

import (
	"encoding/json"
	"slices"
)

func validDemandWorkflow(w ResourceWorkflow) bool {
	var raw map[string]json.RawMessage
	if json.Unmarshal(w.Definition, &raw) != nil {
		return false
	}
	if raw["reporting_mode"] == nil && raw["preview_only"] == nil && raw["required_capabilities"] == nil && (w.Workflow != "pmo-flash" || (w.Version != "0.9.0" && w.Version != "0.8.0" && w.Version != "0.8.0-preview.1")) {
		return true
	}
	if w.Workflow != "pmo-flash" || len(w.Preparation) != 3 || raw["on_terminal"] != nil || raw["complete_after_upload"] != nil || raw["reporting"] != nil {
		return false
	}
	var input struct {
		Branch struct {
			Optional bool
			Default  string `json:"default_from"`
		} `json:"branch_number"`
	}
	if json.Unmarshal(raw["input_rules"], &input) != nil || !input.Branch.Optional || input.Branch.Default != "pmo" {
		return false
	}
	if w.Version == "0.9.0" {
		var delivery struct {
			Requires, Manual []string
			Unsupported      string
			Forbidden        []string `json:"forbid_targets"`
		}
		var ui struct {
			Accept []string `json:"on_accept"`
			Repair []string `json:"on_repair"`
		}
		var keys map[string]json.RawMessage
		return json.Unmarshal(raw["delivery"], &keys) == nil && len(keys) == 4 && !w.PreviewOnly && w.ReportingMode == "platform_async_v1" && w.InitialDeveloper != "" && w.Reviewer != "" && w.Pass["manual"] != "" && w.Pass["automation"] != "" && w.Blocked.After > 0 && w.Blocked.Assign != "" && w.MaxReviewRounds >= w.Blocked.After &&
			slices.Equal(w.RequiredCapabilities, []string{"direct_workspace_v1", "manual_local_commit"}) && uniqueJSON(raw["delivery"], &delivery) && delivery.Unsupported == "pause" && slices.Equal(delivery.Requires, []string{"manual_local_commit"}) && slices.Equal(delivery.Manual, []string{"confirm", "commit_if_changed", "complete"}) && slices.Equal(delivery.Forbidden, []string{"master", "main"}) && json.Unmarshal(raw["ui_round"], &ui) == nil && slices.Equal(ui.Accept, []string{"await_manual_confirmation"}) && slices.Equal(ui.Repair, []string{"handoff", "review", "retest"})
	}
	return false
}
