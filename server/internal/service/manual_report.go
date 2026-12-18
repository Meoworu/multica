package service

import "github.com/multica-ai/multica/server/pkg/protocol"

// Counts follow passed, failed, skipped and unverified, in that order.
type manualSummary struct {
	Paths    map[string][4]int `json:"paths"`
	Totals   [4]int            `json:"totals"`
	Disabled map[string]string `json:"disabled"`
}

func manualTotals(paths []protocol.ManualPath) *manualSummary {
	report := &manualSummary{Paths: map[string][4]int{}, Disabled: map[string]string{}}
	for _, p := range paths {
		row := counts(p)
		report.Paths[p.ID] = row
		for i, n := range row {
			report.Totals[i] += n
		}
		for _, a := range p.Assertions {
			if a.Result != "passed" && (a.Required == nil || *a.Required) {
				report.Disabled["accept_commit"] = "required"
			}
		}
	}
	if report.Totals[1] == 0 {
		report.Disabled["repair"] = "noFailure"
	} else {
		report.Disabled["accept_commit"] = "failed"
	}
	if report.Totals[1]+report.Totals[2]+report.Totals[3] == 0 {
		report.Disabled["retest"] = "choose"
	}
	return report
}
