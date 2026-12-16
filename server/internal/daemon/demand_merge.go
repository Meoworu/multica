package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

func (w *demandWorkspace) mergeMaster(ctx context.Context, a *demandAction) error {
	master, e := w.remoteHead(ctx, "master")
	if e != nil || master == "" || w.fetch(ctx, "master", master) != nil {
		return errUnknown
	}
	a.Master = master
	a.Pushed = a.Feature
	if _, e = w.git(ctx, "merge-base", "--is-ancestor", master, a.Feature); e != nil {
		tree, err := w.git(ctx, "merge-tree", "--write-tree", a.Feature, master)
		if err != nil || !demandHex.MatchString(tree) {
			return errors.New("merge_conflict")
		}
		changed, err := w.git(ctx, "diff", "--name-only", "-z", w.BaseSHA, a.Feature)
		if err != nil {
			return errUnknown
		}
		for _, path := range strings.Split(changed, "\x00") {
			if path != "" {
				if _, e = w.git(ctx, "--literal-pathspecs", "diff", "--quiet", a.Feature, tree, "--", path); e != nil {
					a.BusinessChanged = true
				}
			}
		}
		a.Pushed, e = w.git(ctx, "commit-tree", tree, "-p", a.Feature, "-p", master, "-m", "Merge master into "+w.Branch)
		if e != nil || !demandHex.MatchString(a.Pushed) {
			return errUnknown
		}
	}
	a.Status = "merging"
	if demandSave(filepath.Join(w.home(), "delivery.json"), a) != nil {
		return errUnknown
	}
	return w.applyDemandMerge(ctx, a)
}

func (w *demandWorkspace) applyDemandMerge(ctx context.Context, a *demandAction) error {
	if a.Pushed != a.Feature {
		parents, err := w.git(ctx, "show", "-s", "--format=%P", a.Pushed)
		if err != nil || parents != a.Feature+" "+a.Master || w.Head != a.Feature || w.verify(ctx) != nil {
			return errUnknown
		}
		if _, e := w.git(ctx, "merge", "--ff-only", "--no-overwrite-ignore", a.Pushed); e != nil {
			return errUnknown
		}
		w.Head = a.Pushed
		if w.save() != nil {
			return errUnknown
		}
	}
	return nil
}
