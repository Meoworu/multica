package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *Daemon) demandSource(t Task) (string, error) {
	c := t.Demand
	if !c.ValidExecutionVersion() || !d.cfg.LocalControl || t.ChatSessionID != "" || t.IsLeaderTask || c.Epoch < 1 || c.Revision < 1 || c.TaskID != t.ID || c.WorkspaceID != t.WorkspaceID || c.IssueID != t.IssueID || c.ProjectID != t.ProjectID || c.DaemonID != d.cfg.DaemonID || c.ResourceID == "" {
		return "", errOwnership
	}
	if c.General {
		if c.Direct || c.GeneralCapability != protocol.GeneralCapability {
			return "", errOwnership
		}
	} else if !c.Direct || !demandPMO.MatchString(c.PMO) {
		return "", errOwnership
	}
	a, err := findLocalDirectoryAssignment(t.ProjectResources, d.cfg.DaemonID)
	if err != nil || a == nil || a.ValidateExecutionMode() != nil || a.UsesWorktree() != (c.Interaction && c.ExecutionMode == "worktree") || a.RealPath != a.AbsPath {
		return "", errOwnership
	}
	for _, r := range t.ProjectResources {
		var ref localDirectoryRef
		if r.ID == c.ResourceID && r.ResourceType == localDirectoryResourceType && json.Unmarshal(r.ResourceRef, &ref) == nil && ref.DaemonID == c.DaemonID && ref.LocalPath == a.RealPath {
			return a.RealPath, nil
		}
	}
	return "", errOwnership
}

func (d *Daemon) demandReport(ctx context.Context, t Task, w *demandWorkspace, outcome, reason string, evidence any) error {
	c := t.Demand

	body, e := json.Marshal(evidence)
	if e != nil {
		return e
	}
	r := protocol.DemandReport{DemandID: c.DemandID, TaskID: t.ID, Epoch: c.Epoch, Revision: c.Revision, Round: c.Round, Attempt: c.Attempt, Phase: c.Phase, Outcome: outcome, Reason: reason, Evidence: body, ResultDigest: demandDigest(body)}
	if c.ConfirmVersion == 1 {
		r.RunID = c.RunID
	}
	if w != nil {
		r.RunID = w.RunID
		r.FeatureRel = w.FeatureRel
		r.BaseSHA = w.BaseSHA
	}
	if c.General {
		encoded, err := json.Marshal(r)
		if err != nil || len(encoded) > 1<<20 {
			return errors.New("general_report_too_large")
		}
	}
	if d.client.Token() == "" {
		return errors.New("daemon_authorization_missing")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	path := "/api/daemon/tasks/" + url.PathEscape(t.ID) + "/demand"
	err := d.client.postJSON(ctx, path, r, nil)
	if err != nil && (c.ConfirmVersion == 1 || c.Interaction) && outcome != "prepared" && ctx.Err() == nil {
		return d.client.postJSON(ctx, path, r, nil)
	}
	return err
}
