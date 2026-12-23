package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *Daemon) claimDevelopment(ctx context.Context, runtime string) {
	if d.client == nil || !d.cfg.LocalControl || runtime == "" {
		return
	}
	base := "/api/daemon/runtimes/" + runtime + "/development/"
	var cmd *protocol.DevelopmentPreparation
	if err := d.client.postJSON(ctx, base+"claim", struct{}{}, &cmd); err != nil || cmd == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 9*time.Minute)
	defer cancel()
	result := protocol.PreparationResult{ID: cmd.ID, Revision: cmd.Revision}
	if err := d.prepareDevelopment(ctx, cmd, &result); err != nil {
		result.Reason = "repository_unavailable"
		if demandRemoteName.MatchString(err.Error()) {
			result.Reason = err.Error()
		}
	}
	for attempt := 0; attempt < 3; attempt++ {
		if err := d.client.postJSON(ctx, base+"result", result, nil); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second << attempt):
		}
	}
}

func (d *Daemon) prepareDevelopment(ctx context.Context, cmd *protocol.DevelopmentPreparation, result *protocol.PreparationResult) error {
	c := &cmd.Context
	if !d.cfg.LocalControl || c.DaemonID != d.cfg.DaemonID || cmd.ID != c.DemandID || !demandUUID.MatchString(cmd.ID) || !demandPMO.MatchString(c.PMO) {
		return errOwnership
	}
	a, err := findLocalDirectoryAssignment([]ProjectResourceData{{ID: c.ResourceID, ResourceType: localDirectoryResourceType, ResourceRef: cmd.Resource}}, c.DaemonID)
	if err != nil || a == nil || a.ValidateExecutionMode() != nil || a.AbsPath != a.RealPath || a.UsesWorktree() != (c.ExecutionMode == "worktree") {
		return errors.New("resource_missing")
	}
	if !a.UsesWorktree() {
		if d.localPathLocks.Holder(a.RealPath) != "" {
			return errors.New("directory_busy")
		}
		release, e := d.localPathLocks.Acquire(ctx, a.RealPath, cmd.ID, nil)
		if e != nil {
			return e
		}
		defer release()
	}
	w := demandWorkspace{demandIdentity: demandIdentity{Issue: c.IssueID, Source: a.RealPath, Tree: a.RealPath, Branch: c.Branch, PMO: c.PMO}, RunID: c.RunID}
	if err = w.openManaged(ctx, d.cfg.LocalStateDir, c); err != nil {
		return err
	}
	result.Directory, result.Branch, result.Head = w.Tree, w.Branch, w.BaseSHA
	return nil
}
