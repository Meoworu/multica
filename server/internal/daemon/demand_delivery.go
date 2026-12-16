package daemon

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errCandidate = errors.New("candidate_changed")
var errUnknown = errors.New("delivery_unknown")

type demandFinal struct {
	RunID, Branch, Head, CandidateTree, AcceptanceReceiptDigest, FinalDigest string
	IncludedPaths                                                            []string
}
type demandAction struct {
	BusinessChanged         bool
	Approval                string
	Feature, Master, Pushed string
	Status                  string
}

func (w *demandWorkspace) candidate(ctx context.Context, f demandFinal) error {
	if f.RunID != w.RunID || f.Branch != w.Branch || f.Head != w.BaseSHA || !demandHex.MatchString(f.CandidateTree) || len(f.IncludedPaths) == 0 {
		return errCandidate
	}
	if _, e := w.git(ctx, "diff", "--cached", "--quiet", f.Head, "--"); e != nil {
		return errCandidate
	}
	temp, e := os.MkdirTemp(w.home(), "candidate-")
	if e != nil {
		return e
	}
	index := filepath.Join(temp, "index")
	defer os.Remove(temp)
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, e = demandGit(ctx, w.Tree, env, "read-tree", f.Head); e != nil {
		return errCandidate
	}
	for _, rel := range f.IncludedPaths {
		if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\:\x00\n") || rel == "." || strings.HasPrefix(rel, "specs/") || strings.HasPrefix(rel, ".git") || strings.HasPrefix(rel, ".specify/") || strings.HasPrefix(rel, ".env") {
			return errCandidate
		}
		p := filepath.Join(w.Tree, rel)
		if st, err := os.Lstat(p); err == nil {
			if !st.Mode().IsRegular() || !demandClean(p) {
				return errCandidate
			}
		} else if !os.IsNotExist(err) {
			return errCandidate
		}
		if _, e = demandGit(ctx, w.Tree, env, "--literal-pathspecs", "add", "-A", "--", rel); e != nil {
			return errCandidate
		}
	}
	tree, e := demandGit(ctx, w.Tree, env, "write-tree")
	before, err := w.git(ctx, "rev-parse", f.Head+"^{tree}")
	if e != nil || err != nil || tree != f.CandidateTree || before == tree {
		return errCandidate
	}
	return nil
}

func (w *demandWorkspace) deliver(ctx context.Context, c *protocol.DemandContext) (map[string]any, error) {
	a := c.Approval
	if a == nil || a.ActorID == "" || a.Choice != "approve" || a.Head != w.BaseSHA || a.FinalDigest == "" || a.ReportDigest == "" || a.Acceptance != "manual" && a.Acceptance != "automation" {
		return nil, errCandidate
	}
	var f demandFinal
	if demandRead(filepath.Join(w.runDir(), "flash-final.json"), &f) != nil || f.CandidateTree != a.CandidateTree || f.AcceptanceReceiptDigest != a.ReportDigest || f.FinalDigest != a.FinalDigest || f.Head != a.Head {
		return nil, errCandidate
	}
	original := *a
	original.ReconfirmedCommit = ""
	action := demandAction{Approval: demandMapDigest(original)}
	record := filepath.Join(w.home(), "delivery.json")
	if _, e := os.Lstat(record); e == nil {
		var prev demandAction
		if demandRead(record, &prev) != nil || prev.Approval != action.Approval || prev.Feature == "" {
			return nil, errUnknown
		}
		action = prev
		if action.Status == "pushing" || action.Status == "verified" || action.Status == "beta_pending" {
			return w.recoverPush(ctx, c, action)
		}
	} else if !os.IsNotExist(e) {
		return nil, errUnknown
	}
	scope, e := w.scope(ctx, f.CandidateTree)
	if e != nil || demandMapDigest(scope) != a.PublishScope || len(scope.History) > 0 && !a.IncludeHistory {
		return nil, errScope
	}
	if action.Feature == "" {
		if w.verify(ctx) != nil || w.candidate(ctx, f) != nil {
			return nil, errCandidate
		}
		feature, e := w.git(ctx, "commit-tree", f.CandidateTree, "-p", a.Head, "-m", "Deliver "+w.PMO)
		if e != nil || !demandHex.MatchString(feature) {
			return nil, errUnknown
		}
		action.Feature = feature
		action.Status = "committing"
		if demandSave(record, action) != nil {
			return nil, errUnknown
		}
	}
	if w.Head == a.Head {
		if _, e = w.git(ctx, "update-ref", "refs/heads/"+w.Branch, action.Feature, a.Head); e != nil {
			return nil, errUnknown
		}
		w.Head = action.Feature
		if w.save() != nil {
			return nil, errUnknown
		}
	}
	// A restart can find the ref advanced but the index still at the approved base.
	// Rebuild only that exact transition, never discard unrelated staged edits.
	if w.Head == action.Feature {
		identity, err := w.git(ctx, "show", "-s", "--format=%T %P", action.Feature)
		if err != nil || identity != a.CandidateTree+" "+a.Head || w.verify(ctx) != nil {
			return nil, errUnknown
		}
		if _, err = w.git(ctx, "diff", "--cached", "--quiet", action.Feature, "--"); err != nil {
			if action.Status != "committing" || w.candidate(ctx, f) != nil {
				return nil, errCandidate
			}
			if _, err = w.git(ctx, "read-tree", action.Feature); err != nil {
				return nil, errUnknown
			}
		}
		if action.Status == "merging" && action.Pushed != action.Feature {
			master, err := w.remoteHead(ctx, "master")
			if err != nil || master != action.Master {
				return nil, errScope
			}
			if err = w.applyDemandMerge(ctx, &action); err != nil {
				return nil, err
			}
		}
	}
	if action.Pushed == "" {
		if e = w.mergeMaster(ctx, &action); e != nil {
			return nil, e
		}
	}
	if w.verify(ctx) != nil || w.Head != action.Pushed {
		return nil, errUnknown
	}
	if action.BusinessChanged && a.ReconfirmedCommit != action.Pushed {
		return map[string]any{"reconfirmed_commit": action.Pushed}, errors.New("local_review_required")
	}
	return w.push(ctx, c, action)
}
