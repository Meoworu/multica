package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var errCandidate = errors.New("candidate_changed")

// Build a candidate against the pinned parent without staging user files.
// The caller supplies the owned paths and closes the temporary index.
func (w *checkoutWorkspace) workflowIndex(ctx context.Context) (func(...string) (string, error), func(), error) {
	if !gitObjectID.MatchString(w.BaseSHA) {
		return nil, nil, errBranch
	}
	dir, e := os.MkdirTemp("", "multica-candidate-")
	if e != nil {
		return nil, nil, e
	}
	cleanup := func() { os.RemoveAll(dir) }
	git := func(args ...string) (string, error) {
		return checkoutGit(ctx, w.Tree, []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}, args...)
	}
	if _, e = git("read-tree", w.BaseSHA); e != nil {
		cleanup()
		return nil, nil, errCandidate
	}
	return git, cleanup, nil
}

// Called only after the caller checks the action grant. Verify-only retries
// must never create a commit, even if the branch still points to the parent.
func (w *checkoutWorkspace) applyWorkflowCommit(ctx context.Context, tree, msg string, verifyOnly bool, check func() error) (string, error) {
	if !gitObjectID.MatchString(w.BaseSHA) || !gitObjectID.MatchString(tree) || strings.TrimSpace(msg) == "" || check == nil {
		return "", errCandidate
	}
	head, e := w.git(ctx, "rev-parse", "HEAD")
	if e != nil || !gitObjectID.MatchString(head) {
		return "", errBranch
	}
	if _, e = verifyCheckoutHead(ctx, w.Tree, w.Branch, head); e != nil {
		return "", e
	}
	if head != w.BaseSHA {
		// A previous attempt may have committed successfully before losing its receipt.
		proof, e := w.git(ctx, "log", "-1", "--format=%P%n%T%n%B", head)
		if e != nil || strings.TrimSpace(proof) != w.BaseSHA+"\n"+tree+"\n"+msg {
			return "", errCandidate
		}
		// The ref can advance before the index is installed. Never overwrite
		// a possibly user-edited index or acknowledge an incomplete transaction.
		index, err := w.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
		if err != nil || !cleanCheckoutPath(index) {
			return "", errors.New("index_update_failed")
		}
		if _, err = os.Lstat(index + ".lock"); !os.IsNotExist(err) {
			return "", errors.New("index_update_failed")
		}
		if _, err = w.git(ctx, "diff", "--cached", "--quiet", head, "--"); err != nil {
			return "", errors.New("index_update_failed")
		}
		if _, e = verifyCheckoutHead(ctx, w.Tree, w.Branch, head); e != nil {
			return "", e
		}
		return head, nil
	}

	if e = check(); e != nil {
		return "", e
	}
	if verifyOnly {
		return "", errors.New("commit_failed")
	}
	base, e := w.git(ctx, "rev-parse", w.BaseSHA+"^{tree}")
	if e != nil {
		return "", errCandidate
	}
	if base == tree {
		return "", nil
	}
	// Hold Git's index lock until the CAS succeeds. Never stage unapproved bytes.
	index, e := w.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if e != nil || !cleanCheckoutPath(index) {
		return "", errCandidate
	}
	lock := index + ".lock"
	f, e := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", errCandidate
	}
	defer func() {
		if lock != "" {
			os.Remove(lock)
		}
	}()
	if f.Close() != nil {
		return "", errCandidate
	}
	if _, e = checkoutGit(ctx, w.Tree, []string{"GIT_INDEX_FILE=" + lock}, "read-tree", tree); e != nil {
		return "", errCandidate
	}
	sha, e := w.git(ctx, "commit-tree", tree, "-p", w.BaseSHA, "-m", msg)
	if e != nil || !gitObjectID.MatchString(sha) {
		return "", errors.New("commit_failed")
	}
	if e = check(); e != nil {
		return "", e
	}
	if _, e = w.git(ctx, "diff", "--cached", "--quiet", w.BaseSHA, "--"); e != nil {
		return "", errCandidate
	}
	if _, e = verifyCheckoutHead(ctx, w.Tree, w.Branch, w.BaseSHA); e != nil {
		return "", e
	}
	if _, e = w.git(ctx, "update-ref", "refs/heads/"+w.Branch, sha, w.BaseSHA); e != nil {
		return "", errCandidate
	}
	if os.Rename(lock, index) != nil {
		return "", errors.New("index_update_failed")
	}
	lock = ""
	actual, e := w.git(ctx, "rev-parse", "HEAD")
	if e != nil || actual != sha {
		return "", errors.New("commit_unverified")
	}
	return sha, nil
}

// Exclude pre-existing user edits and refuse to attribute subsequent edits
// to the task if their initial fingerprint can no longer be established.
func (w *checkoutWorkspace) protectLocalEdits(filters []string) ([]string, error) {
	if w.bindingDir != "" {
		var protected map[string]string
		file := filepath.Join(w.bindingDir, "protected.json")
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			if readCheckoutFile(file, &protected) != nil {
				return nil, errors.New("local_edit_baseline_unavailable")
			}
			for name, baseline := range protected {
				current, err := localEditFingerprint(w.Tree, name)
				if err != nil || current != baseline {
					return nil, errors.New("local_edit_conflict")
				}
				filters = append(filters, ":(exclude,literal)"+name)
			}
		}
	}
	return filters, nil
}
