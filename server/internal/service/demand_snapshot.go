package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func exactPermissions(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, v := range want {
		if !slices.Contains(got, v) {
			return false
		}
	}
	return true
}

// Runtime advertisements are a preflight only. The actual claim must prove
// the same capabilities even if this runtime has reconnected since then.
func (route demandRoute) checkRuntime(ctx context.Context, tx pgx.Tx, d *demandRecord, obj ResourceObject) error {
	q := db.New(tx)
	a, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: obj.ID, WorkspaceID: d.WorkspaceID})
	if err != nil || a.ArchivedAt.Valid || !CanMemberInvokeAgent(ctx, q, a, d.ActorID, d.WorkspaceID) {
		return ErrDemandForbidden
	}
	var caps []string
	err = tx.QueryRow(ctx, `SELECT ARRAY(SELECT jsonb_array_elements_text(metadata->'capabilities')) FROM agent_runtime
 WHERE workspace_id=$1 AND id=$2 AND daemon_id=$3 AND runtime_mode='local' AND (NOT $4::boolean OR provider='codex')`, d.WorkspaceID, a.RuntimeID, d.DaemonID, d.Preview).Scan(&caps)
	if err != nil {
		return fmt.Errorf("%w: daemon_mismatch", ErrDemandConflict)
	}
	for _, name := range route.Flow.RequiredCapabilities {
		if !slices.Contains(caps, name) {
			return fmt.Errorf("%w: capability_missing_%s", ErrDemandConflict, name)
		}
	}
	return nil
}

func validDemandWorkflow(w ResourceWorkflow) bool {
	var raw map[string]json.RawMessage
	if json.Unmarshal(w.Definition, &raw) != nil {
		return false
	}
	if raw["reporting_mode"] == nil && raw["preview_only"] == nil && raw["required_capabilities"] == nil && (w.Workflow != "pmo-flash" || (w.Version != "0.8.0" && w.Version != "0.8.0-preview.1")) {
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
	if w.PreviewOnly {
		for _, key := range []string{"delivery", "initial_developer", "on_blocked", "on_pass", "reviewer", "acceptance", "ui_round"} {
			if raw[key] != nil {
				return false
			}
		}
		return w.Version == "0.8.0-preview.1" && slices.Equal(w.RequiredCapabilities, []string{protocol.DemandPreviewCapability}) && (w.ReportingMode == "platform_async_v1" || raw["reporting_mode"] == nil)
	}
	if w.Version != "0.8.0" || w.ReportingMode != "platform_async_v1" || w.InitialDeveloper == "" || w.Reviewer == "" || w.Pass["manual"] == "" || w.Pass["automation"] == "" || w.Blocked.After <= 0 || w.Blocked.Assign == "" || w.MaxReviewRounds < w.Blocked.After {
		return false
	}
	var delivery struct {
		Requires, Manual []string
		ForcePush        bool   `json:"force_push"`
		MergeFrom        string `json:"merge_from"`
		PushTo           string `json:"push_to"`
	}
	var ui struct {
		Accept []string `json:"on_accept"`
		Repair []string `json:"on_repair"`
	}
	if json.Unmarshal(raw["delivery"], &delivery) != nil || json.Unmarshal(raw["ui_round"], &ui) != nil {
		return false
	}
	required := []string{"isolated_commit", "merge_master", "push_feature", "receipt_recovery"}
	return exactPermissions(delivery.Requires, required) && exactPermissions(w.RequiredCapabilities, append(required, protocol.DemandCapability)) && !delivery.ForcePush && delivery.MergeFrom == "master" && delivery.PushTo == "current_feature_branch" && slices.Equal(delivery.Manual, []string{"commit", "merge_master", "push_feature", "beta_task_id", "complete"}) &&
		slices.Equal(ui.Accept, []string{"commit", "merge_master", "push_feature", "complete"}) &&
		slices.Equal(ui.Repair, []string{"handoff", "review", "retest"})
}

func ValidateDemandSource(p *ResourcePackage, sub pgtype.UUID, preview bool) error {
	for _, w := range p.Workflows {
		if w.PreviewOnly && !trustedDemandPreview(sub, preview) {
			return ErrDemandForbidden
		}
	}
	return nil
}

func trustedDemandPreview(sub pgtype.UUID, preview bool) bool {
	return preview && sub.Valid && os.Getenv("MULTICA_DEMAND_SUBSCRIPTION_ID") == util.UUIDToString(sub)
}

type demandRoute struct {
	Flow   ResourceWorkflow
	Agents map[string]ResourceObject
	Squad  pgtype.UUID
}

func loadDemandRoute(ctx context.Context, tx pgx.Tx, d *demandRecord, preview bool) (demandRoute, error) {
	var route demandRoute
	_, bindings, err := LoadResourceSnapshot(ctx, db.New(tx), d.WorkspaceID, d.SnapshotID)
	if err != nil {
		return route, err
	}
	var objects []ResourceObject
	if json.Unmarshal(bindings, &objects) != nil {
		return route, ErrDemandConflict
	}
	route.Agents = make(map[string]ResourceObject)
	for _, obj := range objects {
		switch obj.Kind {
		case "workflow":
			if obj.Key == "pmo-flash" {
				if !uniqueJSON(obj.Value, &route.Flow) {
					return route, ErrDemandConflict
				}
				route.Flow.Definition = obj.Value
			}
		case "agent":
			if _, exists := route.Agents[obj.Name]; exists {
				return route, ErrDemandConflict
			}
			route.Agents[obj.Name] = obj
		case "squad":
			var s ResourceSquad
			if json.Unmarshal(obj.Value, &s) == nil && s.Workflow == "pmo-flash" && d.State.Squad == obj.ID {
				route.Squad = obj.ID
			}
		}
	}
	if !route.Squad.Valid || len(route.Flow.RequiredCapabilities) == 0 || !validDemandWorkflow(route.Flow) {
		return route, ErrDemandConflict
	}
	if route.Flow.PreviewOnly && !trustedDemandPreview(d.SubscriptionID, preview) {
		return route, ErrDemandForbidden
	}
	if d.WorkflowVersion != "" && (d.WorkflowVersion != route.Flow.Version || d.Preview != route.Flow.PreviewOnly) {
		return route, ErrDemandConflict
	}
	return route, nil
}

// Joining the issue's existing cycle never extends its original scope.
func pinDemand(ctx context.Context, tx pgx.Tx, issue db.Issue, d *demandRecord) error {
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM issue WHERE workspace_id=$1 AND id=$2 AND project_id=$3 FOR NO KEY UPDATE NOWAIT`, d.WorkspaceID, d.IssueID, d.ProjectID).Scan(&status); err != nil {
		return err
	}
	if status == "done" || status == "cancelled" {
		return ErrDemandConflict
	}
	if issue.AssigneeType.String == "squad" {
		d.State.Squad = issue.AssigneeID
	}
	rows, err := tx.Query(ctx, `SELECT object_id,subscription_id FROM resource_binding
 WHERE workspace_id=$1 AND kind='squad' AND package_key='gflight-international-frontend'
 AND NOT withdrawn AND ($2::uuid IS NULL OR object_id=$2)
 AND EXISTS (SELECT FROM resource_binding w WHERE w.workspace_id=$1
 AND w.subscription_id=resource_binding.subscription_id AND w.kind='workflow'
 AND w.package_key='pmo-flash' AND NOT w.withdrawn)`, d.WorkspaceID, d.State.Squad)
	if err != nil {
		return err
	}
	_, err = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (bool, error) { return true, row.Scan(&d.State.Squad, &d.SubscriptionID) })
	if err != nil {
		return err
	}
	var closed bool
	err = tx.QueryRow(ctx, `SELECT id,closed_at IS NOT NULL FROM resource_cycle WHERE workspace_id=$1 AND issue_id=$2 ORDER BY generation DESC LIMIT 1`, d.WorkspaceID, d.IssueID).Scan(&d.CycleID, &closed)
	if err == pgx.ErrNoRows {
		d.CycleID, err = startResourceCycle(ctx, tx, issue, db.AgentTaskQueue{SquadID: d.State.Squad}, 1)
	}
	if err != nil {
		return err
	}
	if closed {
		return ErrDemandConflict
	}
	return tx.QueryRow(ctx, `SELECT snapshot_id FROM resource_pin WHERE workspace_id=$1 AND cycle_id=$2 AND subscription_id=$3`, d.WorkspaceID, d.CycleID, d.SubscriptionID).Scan(&d.SnapshotID)
}
