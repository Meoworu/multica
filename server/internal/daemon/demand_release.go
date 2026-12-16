package daemon

import (
	"context"
	"os"
	"path/filepath"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func (w *demandWorkspace) release(ctx context.Context) error {
	var archive demandArchive
	meta := filepath.Join(w.home(), "archive.json")
	if demandRead(meta, &archive) != nil || archive.Manifest != demandMapDigest(archive.Items) || archive.Deleted == nil || len(archive.Items) == 0 {
		return errArchive
	}
	unlock, e := execenv.DemandRepoLock(w.Source)
	if e != nil {
		return e
	}
	defer unlock()
	if w.removed(ctx) {
		return nil
	}
	plan, e := w.cleanupPlan(ctx, archive)
	if e != nil {
		return e
	}
	entries, e := w.checkPlan(ctx, archive, plan)
	if e != nil {
		return e
	}
	for _, item := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		path := filepath.Join(w.Tree, item.Path)
		h, e := demandFileHash(path)
		if e != nil || h != item.SHA || os.Remove(path) != nil {
			return errArchive
		}
		archive.Deleted[item.Path] = true
		if demandSave(meta, archive) != nil {
			return errArchive
		}
	}
	if err := w.cleanPlannedFiles(ctx, plan); err != nil {
		return err
	}
	if remaining, e := w.git(ctx, "ls-files", "--others", "-z"); e != nil || remaining != "" || w.verify(ctx) != nil {
		return errArchive
	}
	if demandSave(filepath.Join(w.home(), "removing.json"), w.Head) != nil {
		return errArchive
	}
	_, e = w.origin(ctx, "worktree", "remove", w.Tree)
	return e
}
