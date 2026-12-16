package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

var demandRemoteName = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]*$")
var demandHex = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")
var errBranch = errors.New("branch_conflict")

func demandGit(ctx context.Context, dir string, extra []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "maintenance.auto=false", "-c", "submodule.recurse=false", "-c", "push.followTags=false"}, args...)...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1")
	cmd.Env = append(cmd.Env, extra...)
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}

func (w *demandWorkspace) git(ctx context.Context, args ...string) (string, error) {
	return demandGit(ctx, w.Tree, nil, args...)
}
func (w *demandWorkspace) origin(ctx context.Context, args ...string) (string, error) {
	return demandGit(ctx, w.Source, nil, args...)
}

func (w *demandWorkspace) remoteHead(ctx context.Context, branch string) (string, error) {
	ref := "refs/heads/" + branch
	out, err := w.origin(ctx, "ls-remote", "--heads", w.Remote, ref)
	if err != nil {
		return "", errors.New("remote_unavailable")
	}
	if out == "" {
		return "", nil
	}
	oid, name, _ := strings.Cut(out, "\t")
	if name != ref || !demandHex.MatchString(oid) {
		return "", errBranch
	}
	return oid, nil
}
func (w *demandWorkspace) fetch(ctx context.Context, branch, sha string) error {
	_, err := w.origin(ctx, "fetch", "--no-tags", "--no-write-fetch-head", w.Remote, "refs/heads/"+branch+":refs/remotes/"+w.Remote+"/"+branch)
	if err != nil {
		return errBranch
	}
	actual, err := w.origin(ctx, "rev-parse", "--verify", "refs/remotes/"+w.Remote+"/"+branch)
	if err != nil || actual != sha {
		return errBranch
	}
	return nil
}
func (w *demandWorkspace) createBranch(ctx context.Context) error {
	if _, err := w.origin(ctx, "check-ref-format", "refs/heads/"+w.Branch); err != nil {
		return errBranch
	}
	url, e := w.origin(ctx, "remote", "get-url", "--all", w.Remote)
	push, p := w.origin(ctx, "remote", "get-url", "--push", "--all", w.Remote)
	if e != nil || p != nil || url == "" || strings.Contains(url, "\n") || url != push {
		return errBranch
	}
	w.RemoteDigest = demandDigest([]byte(url))
	remote, err := w.remoteHead(ctx, w.Branch)
	if err != nil {
		return err
	}
	ref := "refs/heads/" + w.Branch
	local, err := w.origin(ctx, "for-each-ref", "--format=%(objectname) %(refname)", ref)
	if err != nil {
		return errBranch
	}
	start := strings.TrimSuffix(local, " "+ref)
	if local != "" && !demandHex.MatchString(start) {
		return errBranch
	}
	if remote != "" {
		if err = w.fetch(ctx, w.Branch, remote); err != nil {
			return err
		}
		if start == "" {
			start = remote
		} else if _, e := w.origin(ctx, "merge-base", "--is-ancestor", start, remote); e == nil {
			start = remote
		} else if _, e = w.origin(ctx, "merge-base", "--is-ancestor", remote, start); e != nil {
			return errBranch
		}
	}
	if start == "" {
		start, err = w.remoteHead(ctx, "master")
		if err != nil || start == "" || w.fetch(ctx, "master", start) != nil {
			return errBranch
		}
	}
	release, err := execenv.DemandRepoLock(w.Source)
	if err != nil {
		return err
	}
	defer release()
	listing, err := w.origin(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil || strings.Contains("\x00"+listing, "\x00branch "+ref+"\x00") {
		return errors.New("branch_busy")
	}
	if local == "" {
		_, err = w.origin(ctx, "worktree", "add", "--no-track", "-b", w.Branch, w.Tree, start)
	} else {
		old := strings.TrimSuffix(local, " "+ref)
		check, e := w.origin(ctx, "rev-parse", "--verify", ref)
		if e != nil || check != old {
			return errBranch
		}
		_, err = w.origin(ctx, "worktree", "add", w.Tree, w.Branch)
		if err == nil && old != start {
			_, err = w.git(ctx, "merge", "--ff-only", "--no-overwrite-ignore", start)
		}
	}
	if err != nil {
		return errBranch
	}
	w.BaseSHA = start
	w.Head = start
	admin, e := w.git(ctx, "rev-parse", "--absolute-git-dir")
	if e != nil || filepath.Dir(admin) != filepath.Join(w.Common, "worktrees") {
		return errOwnership
	}
	w.Admin = admin
	return w.verify(ctx)
}
