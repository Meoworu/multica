package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errOwnership = errors.New("workspace_conflict")
var demandUUID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var demandPMO = regexp.MustCompile("^(FD|PT|TRAIN)-[0-9]+$")

type demandIdentity struct {
	Issue, Source, Tree, Branch, Remote, PMO string
}
type demandWorkspace struct {
	Config     *platformManifest
	bindingDir string
	demandIdentity
	Materials                  map[string]string
	MaterialState              *protocol.MaterialState
	UI                         materialUI
	MaterialDigest, TechDocURL string
	SourceRevision             int64
	BaseSHA, RunID, FeatureRel string
}

func demandDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func demandClean(path string) bool {
	real, e := filepath.EvalSymlinks(path)
	return e == nil && real == path && filepath.IsAbs(real)
}
func demandRead(path string, target any) error {
	if !demandClean(path) {
		return errOwnership
	}
	st, e := os.Stat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
		return errOwnership
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(data, target)
}
func demandFileHash(path string) (string, error) {
	if !demandClean(path) {
		return "", errOwnership
	}
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		return "", errOwnership
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil)), e
}

// The binding is private to this device. Never reconstruct a lost checkout
// from the current branch after a prepared receipt.
type managedBinding struct {
	Identity                                  demandIdentity
	Demand, Device, Resource, Run, Mode, Head string
}

func atomicDemandFile(path string, data []byte, mode os.FileMode) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".demand-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Chmod(mode)
	}
	if err := f.Close(); err != nil || e != nil {
		return errOwnership
	}
	return os.Rename(f.Name(), path)
}

// localEditFingerprint covers content, deletion, executable bits and link targets.
// Never follow a link outside the checkout when comparing a protected path.
func localEditFingerprint(root, name string) (string, error) {
	if !filepath.IsLocal(name) {
		return "", errOwnership
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	st, err := dir.Lstat(name)
	if os.IsNotExist(err) {
		return "deleted", nil
	}
	if err != nil {
		return "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		target, err := dir.Readlink(name)
		return "link:" + demandDigest([]byte(target)), err
	}
	if !st.Mode().IsRegular() {
		return "", errOwnership
	}
	file, err := dir.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%o:%x", st.Mode().Perm(), hash.Sum(nil)), nil
}

func (w *demandWorkspace) openManaged(ctx context.Context, state string, c *protocol.DemandContext) error {
	return w.openCheckout(ctx, state, checkoutBinding{
		WorkspaceKey: c.WorkspaceKey, RunID: c.RunID, Owner: c.DemandID, DaemonID: c.DaemonID, ResourceID: c.ResourceID,
		ExecutionMode: c.ExecutionMode, PreviousWorkspace: c.PreviousWorkspace, PreparedHead: c.PreparedHead,
		BaseSHA: c.BaseSHA, Deliver: c.Command == protocol.DemandDeliver, Legacy: true, BaseBranch: "master",
	})
}

type checkoutBinding struct {
	WorkspaceKey, RunID, Owner, DaemonID, ResourceID, ExecutionMode string
	PreviousWorkspace, PreparedHead, BaseSHA, BaseBranch            string
	Deliver, Legacy                                                 bool
}

func (w *demandWorkspace) openCheckout(ctx context.Context, state string, c checkoutBinding) error {
	namespace := "workflow"
	if c.Legacy {
		namespace = "managed-demand"
	}
	if !filepath.IsAbs(state) || !demandUUID.MatchString(c.WorkspaceKey) || c.WorkspaceKey != c.RunID || !demandClean(w.Source) {
		return errOwnership
	}
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	state, e := filepath.EvalSymlinks(state)
	if e != nil {
		return e
	}
	dir := filepath.Join(state, namespace, c.WorkspaceKey)
	if rel, e := filepath.Rel(w.Source, dir); e != nil || filepath.IsLocal(rel) {
		return errOwnership
	}
	if !demandClean(state) {
		return errOwnership
	}
	for _, part := range []string{filepath.Dir(dir), dir} {
		if e := os.Mkdir(part, 0700); e != nil && !os.IsExist(e) {
			return errOwnership
		}
		if !demandClean(part) {
			return errOwnership
		}
	}
	switch c.ExecutionMode {
	case "worktree":
		w.Tree = filepath.Join(dir, "tree")
	case "in_place":
		w.Tree = w.Source
	default:
		return errOwnership
	}
	w.bindingDir = dir
	binding := managedBinding{w.demandIdentity, c.Owner, c.DaemonID, c.ResourceID, c.RunID, c.ExecutionMode, ""}
	file := filepath.Join(dir, "binding.json")
	// Only reuse a worktree proven to belong to this issue on this device.
	// The previous binding is immutable and the new run has its own receipts.
	if c.ExecutionMode == "worktree" && c.PreviousWorkspace != "" {
		if !demandUUID.MatchString(c.PreviousWorkspace) || c.PreviousWorkspace == c.RunID {
			return errOwnership
		}
		var old managedBinding
		previous := filepath.Join(state, namespace, c.PreviousWorkspace)
		if err := demandRead(filepath.Join(previous, "binding.json"), &old); err == nil {
			managed := filepath.Join(state, namespace)
			rel, err := filepath.Rel(managed, old.Identity.Tree)
			if err != nil || !filepath.IsLocal(rel) || filepath.Base(rel) != "tree" || !demandUUID.MatchString(filepath.Dir(rel)) ||
				old.Run != c.PreviousWorkspace || old.Identity.Issue != w.Issue || old.Identity.Branch != w.Branch || old.Identity.Source != w.Source || old.Device != c.DaemonID || old.Resource != c.ResourceID || old.Mode != "worktree" {
				return errOwnership
			}
			w.Tree = old.Identity.Tree
			binding.Identity = w.demandIdentity
			if _, err := os.Lstat(file); os.IsNotExist(err) && c.PreparedHead == "" && c.BaseSHA == "" && !c.Deliver {
				if !demandClean(w.Tree) {
					return errOwnership
				}
				head, e := w.git(ctx, "rev-parse", "HEAD")
				if e != nil || !demandHex.MatchString(head) {
					return errBranch
				}
				if _, e = prepareDirect(ctx, w.Tree, w.Branch, head); e != nil {
					return e
				}
				if changes, e := w.git(ctx, "status", "--porcelain", "--untracked-files=all", "--", ".", ":(exclude)specs", ":(exclude).multica", ":(exclude).specify"); e != nil || changes != "" {
					return errors.New("dirty_workspace")
				}
				binding.Head = head
				raw, e := json.Marshal(binding)
				if e != nil {
					return e
				}
				if e = atomicDemandFile(file, raw, 0600); e != nil {
					return e
				}
			}
		} else if !os.IsNotExist(err) {
			return errOwnership
		}
	}
	var saved managedBinding
	_, statErr := os.Lstat(file)
	if !os.IsNotExist(statErr) {
		if demandRead(file, &saved) != nil {
			return errOwnership
		}
		bound := binding
		bound.Head = saved.Head
		if bound != saved || !demandHex.MatchString(saved.Head) {
			return errOwnership
		}
	}
	retry := false
	if c.PreparedHead != "" && (statErr != nil || saved.Head != c.PreparedHead) {
		return errOwnership
	}
	if c.Legacy && c.PreparedHead == "" && statErr == nil && c.BaseSHA == "" && !c.Deliver {
		// Only retry a pending checkout if no result was recorded.
		if _, e := os.Lstat(filepath.Join(dir, "config.json")); os.IsNotExist(e) {
			if w.Tree == w.Source {
				branch, err := w.origin(ctx, "branch", "--show-current")
				retry = err == nil && branch != w.Branch
			} else {
				_, e = os.Lstat(w.Tree)
				retry = os.IsNotExist(e)
			}
		}
	}
	if os.IsNotExist(statErr) || retry {
		if c.BaseSHA != "" || c.Deliver {
			return errOwnership
		}
		if w.Tree != w.Source {
			if _, e := os.Lstat(w.Tree); !os.IsNotExist(e) {
				return errOwnership
			}
		}
		_, e = prepareCheckout(ctx, w.Source, w.Tree, w.Branch, "", c.BaseBranch, c.Legacy, func(sha string) error {
			if retry && sha != saved.Head {
				return errBranch
			}
			if w.Tree == w.Source && !retry {
				protected := make(map[string]string)
				for _, args := range [][]string{{"diff", "--no-renames", "--name-only", "-z", "HEAD", "--"}, {"ls-files", "--others", "--exclude-standard", "-z"}} {
					paths, err := w.origin(ctx, args...)
					if err != nil {
						return err
					}
					for _, name := range splitGitPaths(paths) {
						if c.Legacy {
							switch strings.SplitN(name, "/", 2)[0] {
							case "specs", ".multica", ".specify", ".gitignore":
								continue // handled by the managed configuration policy
							}
						}
						fingerprint, err := localEditFingerprint(w.Source, name)
						if err != nil {
							return err
						}
						protected[name] = fingerprint
					}
				}
				raw, err := json.Marshal(protected)
				if err != nil {
					return err
				}
				if err = atomicDemandFile(filepath.Join(dir, "protected.json"), raw, 0600); err != nil {
					return err
				}
			}
			saved = binding
			saved.Head = sha
			data, _ := json.Marshal(saved)
			return atomicDemandFile(file, data, 0600)
		})
		if e != nil {
			return e
		}
	}
	binding.Head = saved.Head
	if saved != binding || !demandHex.MatchString(saved.Head) || c.BaseSHA != "" && c.BaseSHA != saved.Head || !demandClean(w.Tree) {
		return errOwnership
	}
	common, e := w.origin(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	other, err := w.git(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if e != nil || err != nil || common != other {
		return errOwnership
	}
	w.BaseSHA = saved.Head
	if !c.Deliver {
		if _, e = prepareDirect(ctx, w.Tree, w.Branch, w.BaseSHA); e != nil {
			return e
		}
	}
	return nil
}
