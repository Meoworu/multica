package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"path/filepath"
	"slices"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *Daemon) demandSource(t Task, provider string) (string, error) {
	c := t.Demand
	if c == nil || !d.cfg.LocalControl || t.ChatSessionID != "" || t.IsLeaderTask || c.Version != protocol.DemandVersion || c.Epoch < 1 || c.Revision < 1 || c.TaskID != t.ID || c.WorkspaceID != t.WorkspaceID || c.IssueID != t.IssueID || c.ProjectID != t.ProjectID || c.DaemonID != d.cfg.DaemonID || c.ResourceID == "" || !demandUUID.MatchString(c.SnapshotID) {
		return "", errOwnership
	}
	if c.Preview {
		if provider != "codex" || !demandPreviewEnabled(c.WorkspaceID) || c.WorkflowVersion != "0.8.0-preview.1" || !slices.Contains([]string{"prepare", "materials", "specify", "plan", "tasks"}, c.Phase) || c.Command != protocol.DemandPrepare && c.Command != protocol.DemandExecute {
			return "", execenv.ErrDemandGuard
		}
	} else if c.WorkflowVersion != "0.8.0" || !d.demandAdapters[provider].ready() {
		// Never fall through to a normal agent while either provider is uncertified.
		return "", execenv.ErrDemandGuard
	}
	a, err := findLocalDirectoryAssignment(t.ProjectResources, d.cfg.DaemonID)
	if err != nil || a == nil || a.ValidateExecutionMode() != nil || a.RealPath != a.AbsPath {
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

func (d *Daemon) demandReport(ctx context.Context, t Task, w *demandWorkspace, outcome, reason string, evidence map[string]any) error {
	c := t.Demand
	body, e := json.Marshal(evidence)
	if e != nil {
		return e
	}
	r := protocol.DemandReport{DemandID: c.DemandID, TaskID: t.ID, Epoch: c.Epoch, Revision: c.Revision, Round: c.Round, Attempt: c.Attempt, Phase: c.Phase, Outcome: outcome, Reason: reason, Evidence: body, ResultDigest: demandDigest(body)}
	if w != nil {
		r.RunID = w.RunID
		r.FeatureRel = w.FeatureRel
		r.BaseSHA = w.BaseSHA
	}
	if d.client.Token() == "" {
		return errors.New("daemon_authorization_missing")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return d.client.postJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(t.ID)+"/demand", r, nil)
}

func (d *Daemon) handleDemand(ctx context.Context, t Task, provider string, log *slog.Logger) bool {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := d.watchTaskCancellation(run, t.ID, 5*time.Second, log)
	go func() {
		select {
		case <-stopped:
			cancel()
		case <-run.Done():
		}
	}()
	var w *demandWorkspace
	var evidence map[string]any
	start := time.Now().UTC()
	source, e := d.demandSource(t, provider)
	if e == nil {
		if _, e = d.startTaskWithIntent(run, t); e != nil {
			return false
		}
		if e = d.demandReport(run, t, nil, "started", "", map[string]any{"started_at": start}); e == nil {
			go d.demandHeartbeat(run, cancel, t)
			var release func()
			w, release, e = openDemand(run, filepath.Dir(d.cfg.WorkspacesRoot), source, t.Demand)
			if e == nil {
				defer release()
				t.demandTree = w.Tree
				var unlock func()
				unlock, e = d.localPathLocks.Acquire(run, w.Tree, t.ID, nil)
				if e == nil {
					defer unlock()
					if d.verifyWorkbenchTask(t, provider) != nil {
						e = errors.New("grant_expired")
					} else {
						adapter := d.demandAdapters[provider]
						if t.Demand.Preview {
							adapter = demandAdapter{member: previewDemandMember}
						}
						if !t.Demand.Preview && (t.Demand.Command == protocol.DemandExecute || t.Demand.Command == protocol.DemandDeliver) {
							e = d.ensureTaskSkillBundles(run, &t)
						}
						if e == nil {
							evidence, e = d.runDemandPhase(run, w, t, adapter)
						}
					}
				}
			}
		}
	}
	if evidence == nil {
		evidence = map[string]any{}
	}
	evidence["started_at"] = start
	evidence["completed_at"] = time.Now().UTC()
	outcome, reason := "completed", ""
	if e != nil {
		outcome = "failed"
		reason = "recovery_unverified"
		if demandRemoteName.MatchString(e.Error()) {
			reason = e.Error()
		}
	}
	if run.Err() != nil {
		outcome = "aborted"
		reason = "cancelled"
	}
	final, done := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer done()
	if reportErr := d.demandReport(final, t, w, outcome, reason, evidence); reportErr != nil {
		log.Warn("Demand report not acknowledged", "phase", t.Demand.Phase)
		outcome = "failed"
		reason = "demand_report_unavailable"
	}
	result := TaskResult{Status: outcome, Comment: reason}
	if w != nil {
		result.WorkDir = w.Tree
		result.BranchName = w.Branch
	}
	if outcome != "completed" {
		result.FailureReason = "local_directory_error"
	}
	d.reportTaskResult(final, t.ID, result, log)
	return outcome == "completed"
}

func (d *Daemon) runDemandPhase(ctx context.Context, w *demandWorkspace, t Task, adapter demandAdapter) (map[string]any, error) {
	c := t.Demand
	member := adapter.member
	if !c.Preview && !adapter.ready() {
		return nil, execenv.ErrDemandGuard
	}
	if c.Command == protocol.DemandRelease && !c.Preview && w.removed(ctx) {
		return nil, nil
	}
	if w.verify(ctx) != nil {
		return nil, errOwnership
	}
	switch c.Command {
	case protocol.DemandPrepare:
		if c.Phase != "prepare" {
			return nil, errOwnership
		}
		return map[string]any{"worktree": w.Tree, "base_sha": w.BaseSHA}, nil
	case protocol.DemandExecute:
		if member == nil || c.Phase == "prepare" {
			return nil, execenv.ErrDemandGuard
		}
		if !c.Preview {
			member = func(ctx context.Context, t Task, _ string, env map[string]string) (map[string]any, error) {
				return w.guardedCall(ctx, t, env, adapter.member)
			}
		}
		evidence, e := w.execute(ctx, t, member)
		if e == nil && (c.Phase == "manual" || c.Phase == "automation") && evidence["acceptance_result"] == "passed" {
			candidate, _ := evidence["candidate_tree"].(string)
			if !demandHex.MatchString(candidate) {
				return nil, errCandidate
			}
			scope, err := w.scope(ctx, candidate)
			if err != nil {
				return nil, err
			}
			evidence["history"] = scope.History
			evidence["publish_scope"] = demandMapDigest(scope)
		}
		return evidence, e
	}
	if c.Preview {
		return nil, execenv.ErrDemandGuard
	}
	if c.Command != protocol.DemandRelease && w.reconcileRun(c) != nil {
		return nil, errRun
	}
	switch c.Command {
	case protocol.DemandDeliver:
		w.adapter = adapter
		if w.Head == w.BaseSHA {
			if adapter.inspect == nil {
				return nil, execenv.ErrDemandGuard
			}
			env, e := w.memberEnv(c)
			if e != nil {
				return nil, e
			}
			_, e = w.guardedCall(ctx, t, env, func(ctx context.Context, t Task, tree string, env map[string]string) (map[string]any, error) {
				return nil, adapter.inspect(ctx, t, tree, env)
			})
			if e != nil {
				return nil, errCandidate
			}
		}
		return w.deliver(ctx, c)
	case protocol.DemandArchive:
		return d.archiveDemand(ctx, w, t)
	case protocol.DemandRelease:
		return nil, w.release(ctx)
	}
	return nil, errOwnership
}
