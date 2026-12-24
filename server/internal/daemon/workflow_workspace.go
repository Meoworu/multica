package daemon

import (
	"context"
	"encoding/json"
)

// workflowCheckout is supplied by the trusted task placement path. No paths
// or permission flags are read from comments or agent output.
type workflowCheckout struct {
	Project, Issue, Cycle, Device, Resource string
	Branch, BaseBranch, Head                string
	Write                                   bool
}

// An absent branch leaves the task without a writable Git checkout. Callers
// retain the normal directory lease for the duration of in-place execution.
func prepareWorkflowWorkspace(ctx context.Context, state string, a *localDirectoryAssignment, spec workflowCheckout) (*checkoutWorkspace, error) {
	if spec.Branch == "" {
		return nil, nil
	}
	if a == nil || !spec.Write || spec.Device == "" || spec.Device != a.Ref.DaemonID || spec.Resource == "" || spec.Project == "" || spec.Issue == "" || a.ValidateExecutionMode() != nil {
		return nil, errOwnership
	}
	mode := localDirectoryModeInPlace
	if a.UsesWorktree() {
		mode = localDirectoryModeWorktree
	}
	w := &checkoutWorkspace{checkoutIdentity: checkoutIdentity{Issue: spec.Issue, Source: a.RealPath, Branch: spec.Branch}, RunID: spec.Cycle}
	err := w.openCheckout(ctx, state, checkoutBinding{WorkspaceKey: spec.Cycle, RunID: spec.Cycle, Owner: spec.Project, DaemonID: spec.Device, ResourceID: spec.Resource, ExecutionMode: mode, PreparedHead: spec.Head, BaseSHA: spec.Head, BaseBranch: spec.BaseBranch})
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (d *Daemon) openTaskCheckout(ctx context.Context, task Task, a *localDirectoryAssignment) (*checkoutWorkspace, error) {
	c := task.Checkout
	if !d.cfg.LocalControl || c == nil || c.Branch == "" || c.Project != task.ProjectID || a == nil || task.IsLeaderTask || task.ChatSessionID != "" || c.Device != d.cfg.DaemonID {
		return nil, errOwnership
	}
	for _, r := range task.ProjectResources {
		if r.ID != c.Resource || r.ResourceType != localDirectoryResourceType {
			continue
		}
		var ref localDirectoryRef
		if json.Unmarshal(r.ResourceRef, &ref) != nil || ref.DaemonID != c.Device || ref.LocalPath != a.Ref.LocalPath || ref.ExecutionMode != a.Ref.ExecutionMode {
			return nil, errOwnership
		}
		return prepareWorkflowWorkspace(ctx, d.cfg.LocalStateDir, a, workflowCheckout{Project: c.Project, Issue: task.IssueID, Cycle: c.Cycle, Device: c.Device, Resource: c.Resource, Branch: c.Branch, Write: true})
	}
	return nil, errOwnership
}
