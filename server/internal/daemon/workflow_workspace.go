package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// workflowCheckout is supplied by the trusted task placement path. No paths
// or permission flags are read from comments or agent output.
type workflowCheckout struct {
	Project, Issue, Cycle, Device, Resource string
	Branch, BaseBranch, Head                string
	Write                                   bool
}

// An absent branch leaves the task without a writable Git checkout. Callers
// retain the normal directory lease for the duration of in-place execution.
func prepareWorkflowWorkspace(ctx context.Context, state string, a *localDirectoryAssignment, spec workflowCheckout) (*checkoutWorkspace, error) {
	if spec.Branch == "" {
		return nil, nil
	}
	if a == nil || !spec.Write || spec.Device == "" || spec.Device != a.Ref.DaemonID || spec.Resource == "" || spec.Project == "" || spec.Issue == "" || a.ValidateExecutionMode() != nil {
		return nil, errOwnership
	}
	mode := localDirectoryModeInPlace
	if a.UsesWorktree() {
		mode = localDirectoryModeWorktree
	}
	w := &checkoutWorkspace{checkoutIdentity: checkoutIdentity{Issue: spec.Issue, Source: a.RealPath, Branch: spec.Branch}, RunID: spec.Cycle}
	err := w.openCheckout(ctx, state, checkoutBinding{WorkspaceKey: spec.Cycle, RunID: spec.Cycle, Owner: spec.Project, DaemonID: spec.Device, ResourceID: spec.Resource, ExecutionMode: mode, PreparedHead: spec.Head, BaseSHA: spec.Head, BaseBranch: spec.BaseBranch})
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (d *Daemon) openTaskCheckout(ctx context.Context, task Task, a *localDirectoryAssignment) (*checkoutWorkspace, error) {
	c := task.Checkout
	if !d.cfg.LocalControl || c == nil || c.Project != task.ProjectID || a == nil || task.IsLeaderTask || task.ChatSessionID != "" || c.Device != d.cfg.DaemonID {
		return nil, errOwnership
	}
	for _, r := range task.ProjectResources {
		if r.ID != c.Resource || r.ResourceType != localDirectoryResourceType {
			continue
		}
		var ref localDirectoryRef
		if json.Unmarshal(r.ResourceRef, &ref) != nil || ref.DaemonID != c.Device || ref.LocalPath != a.Ref.LocalPath || ref.ExecutionMode != a.Ref.ExecutionMode {
			return nil, errOwnership
		}
		if !checkoutUUID.MatchString(c.Cycle) || !cleanCheckoutPath(a.RealPath) {
			return nil, errOwnership
		}
		file := filepath.Join(d.cfg.LocalStateDir, "workflow", c.Cycle, "binding.json")
		if _, err := os.Lstat(file); os.IsNotExist(err) {
			// The form supplies a default branch even for plain folders.
			// Never downgrade an existing binding or a broken Git root.
			for dir := a.RealPath; ; dir = filepath.Dir(dir) {
				if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
					if c.Branch == "" {
						return nil, nil
					}
					break
				}
				if filepath.Dir(dir) == dir {
					if _, err := checkoutGit(ctx, a.RealPath, nil, "rev-parse", "--git-dir"); err == nil {
						return nil, errOwnership
					}
					return &checkoutWorkspace{checkoutIdentity: checkoutIdentity{Tree: a.RealPath}}, nil
				}
			}
		} else if c.Branch == "" {
			var saved managedBinding
			state, err := filepath.EvalSymlinks(d.cfg.LocalStateDir)
			if err != nil || readCheckoutFile(filepath.Join(state, "workflow", c.Cycle, "binding.json"), &saved) != nil || saved.Identity.Branch == "" {
				return nil, errOwnership
			}
			copy := *c
			copy.Branch = saved.Identity.Branch
			c = &copy
		}
		return prepareWorkflowWorkspace(ctx, d.cfg.LocalStateDir, a, workflowCheckout{Project: c.Project, Issue: task.IssueID, Cycle: c.Cycle, Device: c.Device, Resource: c.Resource, Branch: c.Branch, Write: true})
	}
	return nil, errOwnership
}

// The private socket lives only while this task holds the directory lease.
// The caller supplies a branch, never a path, resource or project.
func (d *Daemon) serveBranchChoice(ctx context.Context, task Task, a *localDirectoryAssignment) (string, func(), error) {
	dir, err := os.MkdirTemp("", "mc-")
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "git")
	ln, err := net.Listen("unix", path)
	if err != nil {
		os.Remove(dir)
		return "", nil, err
	}
	var mu sync.Mutex
	active := true
	server := &http.Server{ReadTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(out, r.Body, 1024))
		branch := strings.TrimSpace(string(data))
		if r.Method != "POST" || r.URL.Path != "/prepare" || err != nil || branch == "" {
			http.Error(out, "expected branch", 400)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if !active || ctx.Err() != nil {
			http.Error(out, "task ended", 410)
			return
		}
		c := *task.Checkout
		c.Branch = branch
		chosen := task
		chosen.Checkout = &c
		w, err := d.openTaskCheckout(ctx, chosen, a)
		if err != nil {
			http.Error(out, err.Error(), 409)
			return
		}
		fmt.Fprint(out, w.Tree)
	})}
	go server.Serve(ln)
	return "\nChoose the Git branch from the task before editing. Replace BRANCH and run curl -fsS --unix-socket '" + strings.ReplaceAll(path, "'", "'\\''") + "' --data-raw 'BRANCH' http://localhost/prepare . Work only in the returned directory. On failure resolve the conflict before writing.\n", func() {
		server.Close()
		mu.Lock()
		active = false
		mu.Unlock()
		os.Remove(dir)
	}, nil
}
