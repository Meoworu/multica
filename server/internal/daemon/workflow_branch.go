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

var checkoutRemoteName = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]*$")
var gitObjectID = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")
var errBranch = errors.New("branch_conflict")

func checkoutGit(ctx context.Context, dir string, extra []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := checkoutGitCommand(ctx, dir, extra, args...)
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}

func checkoutGitCommand(ctx context.Context, dir string, extra []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "maintenance.auto=false", "-c", "submodule.recurse=false", "-c", "push.followTags=false"}, args...)...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1")
	cmd.Env = append(cmd.Env, extra...)
	return cmd
}

func (w *checkoutWorkspace) git(ctx context.Context, args ...string) (string, error) {
	return checkoutGit(ctx, w.Tree, nil, args...)
}
func (w *checkoutWorkspace) origin(ctx context.Context, args ...string) (string, error) {
	return checkoutGit(ctx, w.Source, nil, args...)
}

func (w *checkoutWorkspace) remoteHead(ctx context.Context, branch string) (string, error) {
	ref := "refs/heads/" + branch
	out, err := w.origin(ctx, "ls-remote", "--heads", w.Remote, ref)
	if err != nil {
		return "", errors.New("remote_unavailable")
	}
	if out == "" {
		return "", nil
	}
	oid, name, _ := strings.Cut(out, "\t")
	if name != ref || !gitObjectID.MatchString(oid) {
		return "", errBranch
	}
	return oid, nil
}
func (w *checkoutWorkspace) fetch(ctx context.Context, branch, sha string) error {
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
func verifyCheckoutHead(ctx context.Context, root, name, expected string) (string, error) {
	return prepareCheckout(ctx, root, root, name, expected, "", nil)
}

func prepareCheckout(ctx context.Context, root, tree, name, expected, baseBranch string, intent func(string) error) (string, error) {
	git := func(args ...string) (string, error) { return checkoutGit(ctx, root, nil, args...) }
	if !cleanCheckoutPath(root) || strings.EqualFold(name, "master") || strings.EqualFold(name, "main") || strings.EqualFold(name, "HEAD") || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "refs/") {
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
	release, e := execenv.WorkflowRepoLock(root)
	if e != nil {
		return "", e
	}
	defer release()
	ref := "refs/heads/" + name
	start, e := git("show-ref", "--hash", "--verify", ref)
	if e != nil {
		// --verify --quiet distinguishes a missing ref from invalid repositories.
		_, err := git("show-ref", "--verify", "--quiet", ref)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			start, e = "", nil
		}
	}
	local := start != ""
	if e != nil {
		return "", errBranch
	}
	var upstream, remoteSource string
	var selected *checkoutWorkspace
	args := []string{"checkout", "--no-overwrite-ignore"}
	if start != "" {
		if !gitObjectID.MatchString(start) {
			return "", errBranch
		}
		args = append(args, name)
	} else {
		remote, e := git("remote")
		if e != nil || !checkoutRemoteName.MatchString(remote) {
			return "", errors.New("select_unique_remote")
		}
		w := checkoutWorkspace{checkoutIdentity: checkoutIdentity{Source: root, Remote: remote}}
		source := name
		start, e = w.remoteHead(ctx, name)
		if e != nil {
			return "", e
		}
		if start == "" {
			if baseBranch == "" {
				// local_directory has no baseline setting. Resolve the remote's
				// advertised default, never the user's current working branch.
				out, err := git("ls-remote", "--symref", remote, "HEAD")
				if err != nil {
					return "", errors.New("remote_unavailable")
				}
				line, _, _ := strings.Cut(out, "\n")
				ref, target, _ := strings.Cut(line, "\t")
				if target != "HEAD" || !strings.HasPrefix(ref, "ref: refs/heads/") {
					return "", errBranch
				}
				baseBranch = strings.TrimPrefix(ref, "ref: refs/heads/")
			}
			if baseBranch == "" || strings.HasPrefix(baseBranch, "-") || strings.HasPrefix(baseBranch, "refs/") {
				return "", errBranch
			}
			if _, err := git("check-ref-format", "refs/heads/"+baseBranch); err != nil {
				return "", errBranch
			}
			source = baseBranch
			start, e = w.remoteHead(ctx, source)
		}
		if e != nil || start == "" || w.fetch(ctx, source, start) != nil {
			return "", errBranch
		}
		selected, remoteSource = &w, source
		if source == name {
			upstream = "refs/remotes/" + remote + "/" + source
			args = append(args, "--track", "-b", name, upstream)
		} else {
			args = append(args, "--no-track", "-b", name, start)
		}
	}
	if selected != nil {
		latest, err := selected.remoteHead(ctx, remoteSource)
		if err != nil || latest != start {
			return "", errBranch
		}
		if remoteSource != name {
			if oid, err := selected.remoteHead(ctx, name); err != nil || oid != "" {
				return "", errBranch
			}
		}
	}
	if intent == nil {
		return "", errBranch
	}
	if err := intent(start); err != nil {
		return "", err
	}
	if tip, err := git("rev-parse", "HEAD"); err != nil || tip != head {
		return "", errBranch
	}
	if branch, err := git("symbolic-ref", "--short", "HEAD"); err != nil || branch != current {
		return "", errBranch
	}
	if local {
		if tip, err := git("rev-parse", "--verify", ref); err != nil || tip != start {
			return "", errBranch
		}
	}
	if tree != root {
		args = []string{"worktree", "add"}
		if upstream != "" {
			args = append(args, "--track", "-b", name, tree, upstream)
		} else if !local {
			args = append(args, "--no-track", "-b", name, tree, start)
		} else {
			args = append(args, tree, name)
		}
	} else if current == name {
		return verifyCheckoutHead(ctx, root, name, start)
	}
	if _, e = git(args...); e != nil {
		return "", errors.New("branch_busy_or_checkout_failed")
	}
	if upstream != "" {
		actual, err := checkoutGit(ctx, tree, nil, "rev-parse", "--symbolic-full-name", "@{upstream}")
		if err != nil || actual != upstream {
			return "", errBranch
		}
	}
	return verifyCheckoutHead(ctx, tree, name, start)
}
