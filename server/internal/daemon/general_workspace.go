package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// The ordinary task holds the directory lease. Serialize ref selection across worktrees too.
func (w *demandWorkspace) prepareGeneral(ctx context.Context) error {
	if !demandUUID.MatchString(w.Issue) || !demandUUID.MatchString(w.RunID) || w.FeatureRel != "specs/general-"+w.Issue || !demandClean(w.Tree) {
		return errOwnership
	}
	release, err := execenv.WorkflowRepoLock(w.Tree)
	if err != nil {
		return err
	}
	defer release()
	git := func(args ...string) (string, error) { return w.git(ctx, args...) }
	current, e := git("symbolic-ref", "--short", "HEAD")
	if e != nil {
		return errBranch
	}
	head, e := git("rev-parse", "HEAD")
	if e != nil || !demandHex.MatchString(head) {
		return errBranch
	}
	if w.BaseSHA != "" {
		if _, e = prepareDirect(ctx, w.Tree, w.Branch, w.BaseSHA); e != nil {
			return e
		}
		if !demandClean(w.runDir()) {
			return errRun
		}
		return nil
	}
	if _, e = prepareDirect(ctx, w.Tree, w.Branch, head); e != nil && !(current != w.Branch && e.Error() == "branch_or_head_changed") {
		return e
	}
	feature := filepath.Join(w.Tree, w.FeatureRel)
	if _, e = os.Lstat(feature); !os.IsNotExist(e) {
		return errOwnership
	}
	if dirty, e := git("status", "--porcelain", "--untracked-files=all"); e != nil || dirty != "" {
		return errors.New("dirty_workspace")
	}
	wt, e := git("worktree", "list", "--porcelain", "-z")
	if e != nil {
		return errBranch
	}
	target := "branch refs/heads/" + w.Branch
	for _, entry := range strings.Split(wt, "\x00") {
		if entry == target && current != w.Branch {
			return errBranch
		}
	}
	if current != w.Branch {
		ref := "refs/heads/" + w.Branch
		oid, e := git("for-each-ref", "--format=%(objectname)", ref)
		if e != nil {
			return errBranch
		}
		args := []string{"checkout", "--no-overwrite-ignore"}
		if oid != "" {
			args = append(args, w.Branch)
		} else {
			remote, e := git("remote")
			if e != nil {
				return errBranch
			}
			if remote != "" {
				if !demandRemoteName.MatchString(remote) || strings.HasPrefix(remote, "-") {
					return errors.New("select_unique_remote")
				}
				w.Remote = remote
				oid, e = w.remoteHead(ctx, w.Branch)
				if e != nil {
					return e
				}
			}
			if oid != "" {
				if w.fetch(ctx, w.Branch, oid) != nil {
					return errBranch
				}
				args = append(args, "--track", "-b", w.Branch, remote+"/"+w.Branch)
			} else {
				oid = head
				args = append(args, "--no-track", "-b", w.Branch, oid)
			}
		}
		if !demandHex.MatchString(oid) {
			return errBranch
		}
		paths, e := git("ls-tree", oid, "--", w.FeatureRel)
		if e != nil || paths != "" {
			return errOwnership
		}
		if _, e = git(args...); e != nil {
			return errBranch
		}
		head = oid
	}
	if _, e = prepareDirect(ctx, w.Tree, w.Branch, head); e != nil {
		return e
	}
	specs := filepath.Join(w.Tree, "specs")
	if e = os.Mkdir(specs, 0700); e != nil && !os.IsExist(e) {
		return errRun
	}
	if !demandClean(specs) || os.Mkdir(feature, 0700) != nil || os.MkdirAll(w.runDir(), 0700) != nil || !demandClean(w.runDir()) {
		return errRun
	}
	w.BaseSHA = head
	return nil
}
