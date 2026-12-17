package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
func prepareDirect(ctx context.Context, root, name, expected string) (string, error) {
	git := func(args ...string) (string, error) { return demandGit(ctx, root, nil, args...) }
	if !demandClean(root) || strings.EqualFold(name, "master") || strings.EqualFold(name, "main") || strings.EqualFold(name, "HEAD") || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "refs/") {
		return "", errBranch
	}
	if _, e := git("check-ref-format", "refs/heads/"+name); e != nil {
		return "", errBranch
	}
	top, e := git("rev-parse", "--show-toplevel")
	if e != nil || top != root {
		return "", errBranch
	}
	current, e := git("symbolic-ref", "--short", "HEAD")
	if e != nil {
		return "", errBranch
	}
	for _, f := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-apply", "rebase-merge", "sequencer"} {
		path, e := git("rev-parse", "--path-format=absolute", "--git-path", f)
		if e != nil {
			return "", errBranch
		}
		if _, e = os.Lstat(path); !os.IsNotExist(e) {
			return "", errors.New("git_operation_in_progress")
		}
	}
	head, e := git("rev-parse", "HEAD")
	if e != nil {
		return "", errBranch
	}
	if expected != "" {
		if current != name || head != expected {
			return "", errors.New("branch_or_head_changed")
		}
		return head, nil
	}
	if files, e := git("ls-files", "--", "specs"); e != nil || files != "" {
		return "", errors.New("tracked_specs")
	}
	if changes, e := git("status", "--porcelain", "--untracked-files=all", "--", ".", ":(exclude)specs"); e != nil || changes != "" {
		return "", errors.New("dirty_workspace")
	}
	if current == name {
		return head, nil
	}
	release, e := execenv.DemandRepoLock(root)
	if e != nil {
		return "", e
	}
	defer release()
	ref := "refs/heads/" + name
	start, e := git("for-each-ref", "--format=%(objectname)", ref)
	if e != nil {
		return "", errBranch
	}
	args := []string{"checkout", "--no-overwrite-ignore"}
	if start != "" {
		if !demandHex.MatchString(start) {
			return "", errBranch
		}
		args = append(args, name)
	} else {
		remote, e := git("remote")
		if e != nil || !demandRemoteName.MatchString(remote) {
			return "", errors.New("select_unique_remote")
		}
		w := demandWorkspace{demandIdentity: demandIdentity{Source: root, Remote: remote}}
		source := name
		start, e = w.remoteHead(ctx, name)
		if e != nil {
			return "", e
		}
		if start == "" {
			source = "master"
			start, e = w.remoteHead(ctx, source)
		}
		if e != nil || start == "" || w.fetch(ctx, source, start) != nil {
			return "", errBranch
		}
		if source == name {
			args = append(args, "--track", "-b", name, remote+"/"+source)
		} else {
			args = append(args, "--no-track", "-b", name, start)
		}
	}
	if paths, e := git("ls-tree", start, "--", "specs"); e != nil || paths != "" {
		return "", errors.New("tracked_specs")
	}
	if _, e = git(args...); e != nil {
		return "", errors.New("branch_busy_or_checkout_failed")
	}
	return prepareDirect(ctx, root, name, start)
}
