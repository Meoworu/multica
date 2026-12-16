package daemon

import (
	"context"
	"path/filepath"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (w *demandWorkspace) push(ctx context.Context, c *protocol.DemandContext, a demandAction) (map[string]any, error) {
	scope, e := w.scope(ctx, c.Approval.CandidateTree)
	if e != nil || demandMapDigest(scope) != c.Approval.PublishScope {
		return nil, errScope
	}
	if master, e := w.remoteHead(ctx, "master"); e != nil || master != a.Master {
		return nil, errScope
	}
	if _, e = w.git(ctx, "diff", "--quiet", a.Pushed, "--"); e != nil {
		return nil, errCandidate
	}
	if _, e = w.git(ctx, "diff", "--cached", "--quiet", a.Pushed, "--"); e != nil {
		return nil, errCandidate
	}
	if _, e = w.git(ctx, "config", "--get", "remote."+w.Remote+".mirror"); e == nil {
		return nil, errScope
	}
	a.Status = "pushing"
	if demandSave(filepath.Join(w.home(), "delivery.json"), a) != nil {
		return nil, errUnknown
	}
	if _, e = w.git(ctx, "push", "--no-follow-tags", "--recurse-submodules=no", w.Remote, a.Pushed+":refs/heads/"+w.Branch); e != nil {
		return nil, errUnknown
	}
	return w.recoverPush(ctx, c, a)
}
func (w *demandWorkspace) recoverPush(ctx context.Context, c *protocol.DemandContext, a demandAction) (map[string]any, error) {
	if w.Head != a.Pushed || w.verify(ctx) != nil {
		return nil, errUnknown
	}
	tip, e := w.remoteHead(ctx, w.Branch)
	if e != nil || tip != a.Pushed || w.fetch(ctx, w.Branch, tip) != nil {
		return nil, errUnknown
	}
	receipt := map[string]any{"issue": w.Issue, "runId": w.RunID, "branch": w.Branch, "remote": w.Remote, "reportDigest": c.Approval.ReportDigest, "finalDigest": c.Approval.FinalDigest, "featureCommit": a.Feature, "masterCommit": a.Master, "pushedCommit": a.Pushed, "businessChanged": false}
	path := filepath.Join(w.runDir(), "delivery-receipt.json")
	if a.BusinessChanged {
		if c.Approval.ReconfirmedCommit != a.Pushed {
			return nil, errUnknown
		}
		receipt["businessChanged"] = true
		receipt["localReview"] = "passed"
		receipt["localAcceptance"] = "passed"
		receipt["reconfirmedCommit"] = a.Pushed
	}
	if c.Approval.Acceptance == "manual" {
		var beta struct{ ChannelID, CommitSHA string }
		if demandRead(filepath.Join(w.runDir(), "speckit-fe-beta.json"), &beta) != nil || beta.ChannelID == "" || beta.CommitSHA != a.Pushed {
			if demandSave(path, receipt) != nil {
				return nil, errUnknown
			}
			if a.Status != "pushing" || w.adapter.beta == nil {
				return nil, errUnknown
			}
			a.Status = "beta_pending"
			if demandSave(filepath.Join(w.home(), "delivery.json"), a) != nil {
				return nil, errUnknown
			}
			id, e := w.adapter.beta(ctx, w.Tree, w.runDir(), a.Pushed)
			if e != nil || id == "" || demandRead(filepath.Join(w.runDir(), "speckit-fe-beta.json"), &beta) != nil || beta.ChannelID != id || beta.CommitSHA != a.Pushed {
				return nil, errUnknown
			}
		}
		receipt["betaCommit"] = a.Pushed
		receipt["betaTaskId"] = beta.ChannelID
	}
	if demandSave(path, receipt) != nil {
		return nil, errUnknown
	}
	a.Status = "verified"
	if demandSave(filepath.Join(w.home(), "delivery.json"), a) != nil {
		return nil, errUnknown
	}
	return map[string]any{"receipt": receipt}, nil
}
