package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/worktreemat"
)

var errDependency = errors.New("dependency_unavailable")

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
func demandFiles(root string) (map[string]string, error) {
	paths := map[string]string{}
	if !demandClean(root) {
		return nil, errOwnership
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return e
		}
		if d.Type()&os.ModeSymlink != 0 {
			link, e := os.Readlink(p)
			if e != nil || filepath.IsAbs(link) {
				return errOwnership
			}
			real, e := filepath.EvalSymlinks(p)
			if e != nil || !strings.HasPrefix(real, root+string(os.PathSeparator)) {
				return errOwnership
			}
			paths[rel] = "link:" + link
			return nil
		}
		if !d.Type().IsRegular() {
			return errOwnership
		}
		hash, e := demandFileHash(p)
		if e != nil {
			return e
		}
		paths[rel] = hash
		return nil
	})
	return paths, err
}
func demandMapDigest(data any) string { b, _ := json.Marshal(data); return demandDigest(b) }

// Do not inherit NODE_OPTIONS or evaluate project scripts during a runtime check.
func demandNode(ctx context.Context, tree string, files map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "--version")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	v := strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
	if err != nil || !regexp.MustCompile(`^[0-9]+[.][0-9]+[.][0-9]+$`).MatchString(v) {
		return errDependency
	}
	for _, name := range []string{".node-version", ".nvmrc"} {
		if files[name] == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(tree, name))
		want := strings.TrimPrefix(strings.TrimSpace(string(b)), "v")
		if err != nil || want == "" || (v != want && !strings.HasPrefix(v, want+".")) {
			return errDependency
		}
	}
	files["node"] = v
	return nil
}
func (w *demandWorkspace) dependencies(ctx context.Context) error {
	cfg, e := worktreemat.LoadConfig(w.Tree)
	if e != nil || len(cfg.Shared) > 0 {
		return errDependency
	}
	if len(cfg.Cow) == 0 {
		if _, e = os.Stat(filepath.Join(w.Tree, "package.json")); e == nil || len(w.Deps) > 0 {
			return errDependency
		}
		return nil
	}
	files := map[string]string{"platform": runtime.GOOS + "/" + runtime.GOARCH}
	lock := false
	for _, name := range []string{"package.json", "yarn.lock", "package-lock.json", "pnpm-lock.yaml", ".node-version", ".nvmrc"} {
		a, ae := demandFileHash(filepath.Join(w.Source, name))
		b, be := demandFileHash(filepath.Join(w.Tree, name))
		if ae != nil && be != nil {
			_, aerr := os.Lstat(filepath.Join(w.Source, name))
			_, berr := os.Lstat(filepath.Join(w.Tree, name))
			if !os.IsNotExist(aerr) || !os.IsNotExist(berr) {
				return errDependency
			}
			continue
		}
		if ae != nil || be != nil || a != b {
			return errDependency
		}
		files[name] = a
		if strings.Contains(name, "lock") {
			lock = true
		}
	}
	if !lock || files["package.json"] == "" || demandNode(ctx, w.Tree, files) != nil {
		return errDependency
	}
	for _, rel := range cfg.Cow {
		if rel != "node_modules" && !strings.HasSuffix(rel, "/node_modules") {
			return errDependency
		}
		if _, e = w.origin(ctx, "check-ignore", "-q", "--", rel); e != nil {
			return errDependency
		}
		paths, e := demandFiles(filepath.Join(w.Source, rel))
		if e != nil || len(paths) == 0 {
			return errDependency
		}
		files["dependency:"+rel] = demandMapDigest(paths)
	}
	if w.Deps == nil {
		for _, rel := range cfg.Cow {
			if _, e = os.Lstat(filepath.Join(w.Tree, rel)); !os.IsNotExist(e) {
				return errDependency
			}
		}
		result, e := worktreemat.Materialize(ctx, worktreemat.MaterializeOptions{WorktreeDir: w.Tree, CowSourceDir: w.Source})
		if e != nil || len(result.BudgetExceeded) > 0 || len(result.Skipped) > 0 {
			return errDependency
		}
	} else if demandMapDigest(w.Deps) != demandMapDigest(files) {
		return errDependency
	}
	for _, rel := range cfg.Cow {
		paths, e := demandFiles(filepath.Join(w.Tree, rel))
		if e != nil || demandMapDigest(paths) != files["dependency:"+rel] {
			return errDependency
		}
	}
	w.Deps = files
	return w.save()
}
