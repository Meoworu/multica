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

func (w *demandWorkspace) openManaged(ctx context.Context, state string, c *protocol.DemandContext) error {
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
	dir := filepath.Join(state, "managed-demand", c.WorkspaceKey)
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
	binding := managedBinding{w.demandIdentity, c.DemandID, c.DaemonID, c.ResourceID, c.RunID, c.ExecutionMode, ""}
	file := filepath.Join(dir, "binding.json")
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
	if statErr == nil && c.BaseSHA == "" && c.Command != protocol.DemandDeliver {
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
		if c.BaseSHA != "" || c.Command == protocol.DemandDeliver {
			return errOwnership
		}
		if w.Tree != w.Source {
			if _, e := os.Lstat(w.Tree); !os.IsNotExist(e) {
				return errOwnership
			}
		}
		_, e = prepareTarget(ctx, w.Source, w.Tree, w.Branch, "", func(sha string) error {
			if retry && sha != saved.Head {
				return errBranch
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
	if c.Command != protocol.DemandDeliver {
		if _, e = prepareDirect(ctx, w.Tree, w.Branch, w.BaseSHA); e != nil {
			return e
		}
	}
	return nil
}
