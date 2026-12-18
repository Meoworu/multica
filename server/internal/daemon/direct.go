package daemon

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Called with the ordinary directory lock held. Control actions never launch a CLI.
func (d *Daemon) runDirect(ctx context.Context, t Task, provider string, slot int, log *slog.Logger) (res TaskResult, err error) {
	c := t.Demand
	var w *demandWorkspace
	evidence := map[string]any{}
	defer func() {
		if errors.Is(err, errStartClaimRejected) {
			return
		}
		final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		status, reason := "completed", ""
		if err != nil || res.Status == "failed" || res.Status == "cancelled" {
			status, reason = "failed", "member_failed"
			if err != nil && demandRemoteName.MatchString(err.Error()) {
				reason = err.Error()
			}
		}
		if reportErr := d.demandReport(final, t, w, status, reason, evidence); reportErr != nil && err == nil {
			err = errors.New("direct_report_failed")
		}
		if err != nil {
			res.Status = "failed"
			res.FailureReason = "local_directory_error"
			res.Comment = err.Error()
		}
	}()
	root, e := d.demandSource(t)
	if e != nil {
		return res, e
	}
	w = &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: c.Branch, PMO: c.PMO, Issue: c.IssueID}, RunID: c.RunID}
	if c.Command == protocol.DemandDeliver {
		if _, e = d.startTaskWithIntent(ctx, t); e != nil {
			return res, e
		}
		return w.commitDirect(ctx, c, evidence)
	}
	if c.Command != protocol.DemandExecute || t.Agent == nil {
		return res, errOwnership
	}
	head, e := prepareDirect(ctx, root, c.Branch, c.BaseSHA)
	if e != nil {
		return res, e
	}
	w.BaseSHA = head
	env, e := w.directEnv(ctx, c, evidence)
	if e != nil {
		return res, e
	}
	if e = d.demandReport(ctx, t, w, "prepared", "", map[string]any{}); e != nil {
		return res, e
	}
	if c.RoleKey == "ui-test" && !demandHex.MatchString(c.PreviousTree) {
		return res, errCandidate
	}
	if c.PreviousTree != "" {
		prior := map[string]any{}
		if w.memberCandidate(ctx, c, prior) != nil || (prior["tree"] != c.PreviousTree && (!c.RecoverWrites || prior["diff"] == "")) {
			return res, errCandidate
		}
	}
	if c.RoleKey == "ui-test" {
		env["QSPEC_AGENT_ROLE"] = c.RoleKey
		env["REVIEWED_HEAD"] = head
		env["REVIEWED_CANDIDATE_TREE"] = c.PreviousTree
	}
	t.directEnv = env
	res, err = d.runner.run(ctx, t, provider, slot, log)
	if err != nil || res.Status != "completed" {
		if err == nil {
			err = errors.New("member_failed")
		}
		return res, err
	}
	res.BranchName = w.Branch
	if _, e = prepareDirect(ctx, root, c.Branch, head); e != nil {
		return res, e
	}
	if e = w.reconcileRun(c); e != nil {
		return res, e
	}
	if w.materials() != nil {
		return res, errRun
	}
	return res, w.memberCandidate(ctx, c, evidence)
}
func (w *demandWorkspace) directEnv(ctx context.Context, c *protocol.DemandContext, ev map[string]any) (map[string]string, error) {
	return w.prepareMaterials(ctx, c, ev)
}
