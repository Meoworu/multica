package service

import (
	"encoding/json"
	"strings"
	"testing"
)

const demandPreviewJSON = `{"workflow":"pmo-flash","version":"0.8.0-preview.1","input_rules":{"branch_number":{"optional":true,"default_from":"pmo"}},"preparation":["materials","product","planning"],"preview_only":true,"required_capabilities":["demand_workspace_preview_v1"]}`

func TestDemandWorkflowVersions(t *testing.T) {
	for body, valid := range map[string]bool{
		demandPreviewJSON:                                                         false,
		`{"workflow":"other","version":"0.8.0"}`:                                  true,
		strings.Replace(demandPreviewJSON, "_preview_v1", "_v1", 1):               false,
		strings.Replace(demandPreviewJSON, "{", `{"delivery":{},`, 1):             false,
		strings.Replace(demandPreviewJSON, "{", `{"reporting_mode":"future",`, 1): false,
		`{"workflow":"pmo-flash","version":"0.7.0","on_terminal":"reporter"}`:     true,
		`{"workflow":"pmo-flash","version":"0.8.0"}`:                              false,
	} {
		var w ResourceWorkflow
		if err := json.Unmarshal([]byte(body), &w); err != nil {
			t.Fatal(err)
		}
		w.Definition = json.RawMessage(body)
		if validDemandWorkflow(w) != valid {
			t.Fatalf("incorrect contract handling for %s", body)
		}
	}
}
