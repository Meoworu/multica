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
)

var errOwnership = errors.New("workspace_conflict")
var checkoutUUID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

type checkoutIdentity struct{ Issue, Source, Tree, Branch, Remote string }
type checkoutWorkspace struct {
	bindingDir string
	checkoutIdentity
	BaseSHA, RunID string
}

func checkoutDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func cleanCheckoutPath(path string) bool {
	real, e := filepath.EvalSymlinks(path)
	return e == nil && real == path && filepath.IsAbs(real)
}
func readCheckoutFile(path string, target any) error {
	if !cleanCheckoutPath(path) {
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

// The binding is private to this device. Never reconstruct a lost checkout
// from the current branch after a prepared receipt.
type managedBinding struct {
	Identity                                   checkoutIdentity
	Project, Device, Resource, Run, Mode, Head string
}

func writeCheckoutFile(path string, data []byte, mode os.FileMode) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".checkout-*")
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
		return "link:" + checkoutDigest([]byte(target)), err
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

type checkoutBinding struct {
	WorkspaceKey, RunID, Owner, DaemonID, ResourceID, ExecutionMode string
	PreparedHead, BaseSHA, BaseBranch                               string
}

func (w *checkoutWorkspace) openCheckout(ctx context.Context, state string, c checkoutBinding) error {
	namespace := "workflow"
	if !filepath.IsAbs(state) || !checkoutUUID.MatchString(c.WorkspaceKey) || c.WorkspaceKey != c.RunID || !cleanCheckoutPath(w.Source) {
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
	if !cleanCheckoutPath(state) {
		return errOwnership
	}
	for _, part := range []string{filepath.Dir(dir), dir} {
		if e := os.Mkdir(part, 0700); e != nil && !os.IsExist(e) {
			return errOwnership
		}
		if !cleanCheckoutPath(part) {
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
	binding := managedBinding{w.checkoutIdentity, c.Owner, c.DaemonID, c.ResourceID, c.RunID, c.ExecutionMode, ""}
	file := filepath.Join(dir, "binding.json")
	var saved managedBinding
	_, statErr := os.Lstat(file)
	if !os.IsNotExist(statErr) {
		if readCheckoutFile(file, &saved) != nil {
			return errOwnership
		}
		bound := binding
		bound.Head = saved.Head
		if bound != saved || !gitObjectID.MatchString(saved.Head) {
			return errOwnership
		}
	}
	if c.PreparedHead != "" && (statErr != nil || saved.Head != c.PreparedHead) {
		return errOwnership
	}
	if os.IsNotExist(statErr) {
		if c.BaseSHA != "" {
			return errOwnership
		}
		if w.Tree != w.Source {
			if _, e := os.Lstat(w.Tree); !os.IsNotExist(e) {
				return errOwnership
			}
		}
		_, e = prepareCheckout(ctx, w.Source, w.Tree, w.Branch, "", c.BaseBranch, func(sha string) error {
			if w.Tree == w.Source {
				protected := make(map[string]string)
				for _, args := range [][]string{{"diff", "--no-renames", "--name-only", "-z", "HEAD", "--"}, {"ls-files", "--others", "--exclude-standard", "-z"}} {
					paths, err := w.origin(ctx, args...)
					if err != nil {
						return err
					}
					for _, name := range splitGitPaths(paths) {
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
				if err = writeCheckoutFile(filepath.Join(dir, "protected.json"), raw, 0600); err != nil {
					return err
				}
			}
			saved = binding
			saved.Head = sha
			data, _ := json.Marshal(saved)
			return writeCheckoutFile(file, data, 0600)
		})
		if e != nil {
			return e
		}
	}
	binding.Head = saved.Head
	if saved != binding || !gitObjectID.MatchString(saved.Head) || c.BaseSHA != "" && c.BaseSHA != saved.Head || !cleanCheckoutPath(w.Tree) {
		return errOwnership
	}
	common, e := w.origin(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	other, err := w.git(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if e != nil || err != nil || common != other {
		return errOwnership
	}
	w.BaseSHA = saved.Head
	_, e = verifyCheckoutHead(ctx, w.Tree, w.Branch, w.BaseSHA)
	return e
}

func splitGitPaths(paths string) []string {
	if paths == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(paths, "\x00"), "\x00")
}
