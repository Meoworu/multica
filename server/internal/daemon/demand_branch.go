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
	return prepareTarget(ctx, root, root, name, expected, nil)
}
func prepareTarget(ctx context.Context, root, tree, name, expected string, intent func(string) error) (string, error) {
	return prepareCheckout(ctx, root, tree, name, expected, "master", true, intent)
}

func prepareCheckout(ctx context.Context, root, tree, name, expected, baseBranch string, legacy bool, intent func(string) error) (string, error) {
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
	var selected *demandWorkspace
	if legacy && intent != nil && tree == root && current != name {
		if changes, err := git("status", "--porcelain", "-z", "--untracked-files=all", "--", ".gitignore"); err != nil || changes != "" {
			return "", errors.New("dirty_gitignore")
		}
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
		if files, e := git("ls-files", "--", "specs"); e != nil || files != "" {
			return "", errors.New("tracked_specs")
		}
		if changes, e := git("status", "--porcelain", "--untracked-files=all", "--", ".", ":(exclude)specs"); e != nil || changes != "" {
			return "", errors.New("dirty_workspace")
		}
		if paths, e := git("ls-tree", start, "--", "specs"); e != nil || paths != "" {
			return "", errors.New("tracked_specs")
		}
	} else {
		if legacy && tree == root {
			e = preflightManaged(ctx, root, start)
		}
		if e != nil {
			return "", e
		}
		if e = intent(start); e != nil {
			return "", e
		}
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
		return prepareDirect(ctx, root, name, start)
	}
	if _, e = git(args...); e != nil {
		return "", errors.New("branch_busy_or_checkout_failed")
	}
	if upstream != "" {
		actual, err := demandGit(ctx, tree, nil, "rev-parse", "--symbolic-full-name", "@{upstream}")
		if err != nil || actual != upstream {
			return "", errBranch
		}
	}
	return prepareDirect(ctx, tree, name, start)
}

func preflightManaged(ctx context.Context, root, start string) error {
	git := func(args ...string) (string, error) { return demandGit(ctx, root, nil, args...) }
	for _, cmd := range [][]string{{"ls-files", "--", "specs", ".multica"}, {"ls-tree", start, "--", "specs", ".multica"}} {
		if files, e := git(cmd...); e != nil || files != "" {
			return errors.New("tracked_runtime_files")
		}
	}
	// Checkout itself rejects overwritten tracked and untracked files. Also
	// protect ignored files and exclude pre-existing edits from later delivery.
	for _, dir := range []string{"specs", ".multica", ".specify"} {
		path := filepath.Join(root, dir)
		if _, e := os.Lstat(path); os.IsNotExist(e) {
			continue
		}
		if e := filepath.Walk(path, func(name string, info os.FileInfo, err error) error {
			if err != nil || !info.IsDir() && !info.Mode().IsRegular() || name == path && !info.IsDir() {
				return errOwnership
			}
			return nil
		}); e != nil {
			return errors.New("unsafe_runtime_path")
		}
	}
	paths, e := git("ls-files", "--others", "-z", "--", ".specify")
	if e != nil {
		return errOwnership
	}
	target, e := git("ls-tree", "-r", "--name-only", "-z", start, "--", ".specify")
	if e != nil {
		return errOwnership
	}
	for _, name := range splitGitPaths(paths) {
		for _, other := range splitGitPaths(target) {
			a, b := strings.ToLower(name)+"/", strings.ToLower(other)+"/"
			if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				return errors.New("runtime_path_collision")
			}
		}
	}
	return nil
}
