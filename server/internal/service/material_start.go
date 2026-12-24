package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func materialRuntimeSupported(metadata []byte) bool {
	var meta struct {
		Capabilities []string `json:"capabilities"`
	}
	return json.Unmarshal(metadata, &meta) == nil && slices.Contains(meta.Capabilities, protocol.MaterialsCapability)
}

func materialPackageSupported(raw []byte) bool {
	var objects []ResourceObject
	if json.Unmarshal(raw, &objects) != nil {
		return false
	}
	for _, o := range objects {
		if o.Kind != "squad" || o.Key != "gflight-international-frontend" {
			continue
		}
		var squad ResourceSquad
		if json.Unmarshal(o.Value, &squad) == nil && squad.SupportsMaterialConfirmation() {
			return true
		}
	}
	return false
}

func checkMaterialStart(ctx context.Context, tx pgx.Tx, ws, sub, runtime pgtype.UUID, interaction *bool) error {
	var raw, metadata []byte
	if err := tx.QueryRow(ctx, `SELECT b.upstream,ar.metadata FROM resource_binding b JOIN agent_runtime ar ON ar.workspace_id=b.workspace_id AND ar.id=$3
 WHERE b.workspace_id=$1 AND b.subscription_id=$2 AND b.kind='squad' AND b.package_key='gflight-international-frontend' AND NOT b.withdrawn`, ws, sub, runtime).Scan(&raw, &metadata); err != nil {
		return err
	}
	if !materialRuntimeSupported(metadata) || !materialPackageSupported(append(append([]byte("["), raw...), ']')) {
		return fmt.Errorf("%w: update the local app and frontend resources for materials_confirmation_v2", ErrDemandConflict)
	}
	var obj ResourceObject
	var squad ResourceSquad
	var meta struct {
		Capabilities []string `json:"capabilities"`
	}
	if json.Unmarshal(raw, &obj) != nil || json.Unmarshal(obj.Value, &squad) != nil {
		return ErrDemandConflict
	}
	*interaction = squad.SupportsInteraction()
	if *interaction && (json.Unmarshal(metadata, &meta) != nil || !slices.Contains(meta.Capabilities, protocol.InteractionCapability) || !slices.Contains(meta.Capabilities, protocol.ConfirmationCapability)) {
		return fmt.Errorf("%w: upgrade daemon for frontend_interaction_v1", ErrDemandConflict)
	}
	return nil
}

// Only v2 distinguishes an unclaimed demand or a denied reservation from an
// owner. Legacy records and unknown recovery states must still block cleanup.
const materialOccupancyQuery = `SELECT EXISTS(SELECT FROM demand_workspace d
 JOIN project_resource other ON other.id=d.resource_id
 JOIN project_resource current ON current.id=$3
 WHERE d.id<>$2 AND d.daemon_id=$1 AND d.pmo=$4 AND d.status<>'released'
 AND NOT (d.state @> '{"materials":{"version":2}}' AND (
   (d.lease_epoch=0 AND d.status='preparing' AND d.state #> '{materials,recovery}' IS NULL)
   OR d.state @> '{"materials":{"recovery":{"safety_check":"occupied"}}}'
 ))
 AND (d.resource_id=$3 OR rtrim(other.resource_ref->>'local_path','/')=rtrim(current.resource_ref->>'local_path','/')))`

func (d *demandRecord) pinMaterialInput(ctx context.Context, tx pgx.Tx, task db.AgentTaskQueue) error {
	var cycle, snapshot pgtype.UUID
	if err := tx.QueryRow(ctx, `SELECT x.cycle_id,p.snapshot_id FROM resource_execution x JOIN resource_pin p ON p.workspace_id=x.workspace_id AND p.cycle_id=x.cycle_id WHERE x.workspace_id=$1 AND x.task_id=$2 AND p.subscription_id=$3`, d.WorkspaceID, task.ID, d.SubscriptionID).Scan(&cycle, &snapshot); err != nil {
		return err
	}
	if d.CycleID.Valid && (d.CycleID != cycle || d.SnapshotID != snapshot) {
		return ErrDemandConflict
	}
	files, raw, err := LoadResourceSnapshot(ctx, db.New(tx), d.WorkspaceID, snapshot)
	if err != nil {
		return err
	}
	if !materialPackageSupported(raw) {
		return ErrDemandConflict
	}
	var pinned []ResourceObject
	if json.Unmarshal(raw, &pinned) != nil {
		return ErrDemandConflict
	}
	for _, o := range pinned {
		if o.Kind == "squad" && o.Key == "gflight-international-frontend" {
			var squad ResourceSquad
			if json.Unmarshal(o.Value, &squad) != nil || squad.SupportsInteraction() != d.State.Interaction {
				return ErrDemandConflict
			}
		}
	}
	if !d.CycleID.Valid {
		enabled := map[string]bool{}
		for _, obj := range pinned {
			if obj.Kind == "agent" && (obj.Key == "product" || obj.Key == "planning") {
				var role ResourceAgent
				if json.Unmarshal(obj.Value, &role) == nil && strings.Contains(role.Instructions, protocol.ConfirmationCapability) {
					enabled[obj.Key] = true
				}
			}
		}
		if d.State.Interaction && len(enabled) != 2 {
			return ErrDemandConflict
		}
		if len(enabled) > 0 {
			if len(enabled) != 2 {
				return ErrDemandConflict
			}
			for _, name := range []string{"clarify", "fe-flash-clarify", "analyze"} {
				if !strings.Contains(string(files["skills/gflight-speckit-"+name+"/SKILL.md"]), protocol.ConfirmationCapability) {
					return ErrDemandConflict
				}
			}
			d.State.ConfirmVersion = 1
			if err = tx.QueryRow(ctx, "SELECT COALESCE(i.manifest_sha256,p.effective_sha256) FROM resource_pin p JOIN resource_snapshot s ON s.id=p.snapshot_id AND s.workspace_id=p.workspace_id LEFT JOIN resource_install i ON i.id=s.base_install_id AND i.workspace_id=p.workspace_id WHERE p.workspace_id=$1 AND p.cycle_id=$2 AND p.subscription_id=$3", d.WorkspaceID, cycle, d.SubscriptionID).Scan(&d.State.Release); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, `UPDATE demand_workspace SET cycle_id=$3,snapshot_id=$4 WHERE workspace_id=$1 AND id=$2`, d.WorkspaceID, d.ID, cycle, snapshot); err != nil {
			return err
		}
		d.CycleID, d.SnapshotID = cycle, snapshot
	}
	occupied, err := d.reserveMaterialDirectory(ctx, tx)
	if err != nil {
		return err
	}
	var released []string
	if err = tx.QueryRow(ctx, `SELECT coalesce(array_agg(run_id::text), ARRAY[]::text[]) FROM demand_workspace WHERE daemon_id=$1 AND pmo=$2 AND status='released' AND run_id IS NOT NULL`, d.DaemonID, d.PMO).Scan(&released); err != nil {
		return err
	}
	safety := "clear"
	if occupied {
		safety = "occupied"
	}
	d.State.Materials.Recovery = &protocol.MaterialRecovery{OperationID: util.UUIDToString(d.RunID), TaskID: util.UUIDToString(d.IssueID), SourcePath: "specs/" + d.PMO + "/materials", SafetyCheck: safety, Stage: "prepared", ReleasedRunIDs: released}
	return nil
}

// The claim saves the reservation in the same transaction. Take the lock in
// a separate statement so the next claimant sees the committed owner.
func (d *demandRecord) reserveMaterialDirectory(ctx context.Context, tx pgx.Tx) (bool, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`,
		"material-directory:"+d.DaemonID+":"+d.PMO); err != nil {
		return false, err
	}
	var occupied bool
	err := tx.QueryRow(ctx, materialOccupancyQuery, d.DaemonID, d.ID, d.ResourceID, d.PMO).Scan(&occupied)
	return occupied, err
}

func materialRequirement(title, description string) string {
	clean := strings.TrimSpace(directPMO.ReplaceAllString(title, ""))
	for _, placeholder := range []string{"PMO", "研发", "开发", "需求", "任务", "前端", "：", ":", "-"} {
		clean = strings.ReplaceAll(clean, placeholder, "")
	}
	if strings.TrimSpace(clean) == "" {
		title = ""
	}
	return strings.TrimSpace(title + "\n" + description)
}

func materialRequirementText(text string) bool {
	text = strings.TrimSpace(text)
	return text != "" && !demandPMO.MatchString(text) && !strings.HasPrefix(text, "https://") &&
		!slices.Contains([]string{"通过", "同意", "确认", "已授权", "已保存"}, text)
}

// SupportsMaterialConfirmation only trusts an explicit versioned declaration.
func (s ResourceSquad) SupportsInteraction() bool {
	return s.SupportsMaterialConfirmation() && slices.Contains(s.RequiredCapabilities, protocol.InteractionCapability)
}
func (s ResourceSquad) SupportsMaterialConfirmation() bool {
	return s.Key == "gflight-international-frontend" && s.MaterialInputVersion == protocol.MaterialsInputVersion && slices.Contains(s.RequiredCapabilities, protocol.MaterialsCapability)
}
