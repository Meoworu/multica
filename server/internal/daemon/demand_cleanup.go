package daemon

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Once preflight succeeds this journal is immutable. On retry a missing
// planned file is already gone, while a changed or new file is never removed.
type demandCleanup struct {
	Manifest string
	Files    map[string]string
}

func (w *demandWorkspace) removed(ctx context.Context) bool {
	var head string
	if demandRead(filepath.Join(w.home(), "removing.json"), &head) != nil || head != w.Head || !demandHex.MatchString(head) {
		return false
	}
	if _, err := os.Lstat(w.Tree); !os.IsNotExist(err) {
		return false
	}
	if _, err := os.Lstat(w.Admin); !os.IsNotExist(err) {
		return false
	}
	ref, err := w.origin(ctx, "rev-parse", "--verify", "refs/heads/"+w.Branch)
	return err == nil && ref == head
}

func (w *demandWorkspace) cleanupPlan(ctx context.Context, archive demandArchive) (demandCleanup, error) {
	p := demandCleanup{Manifest: archive.Manifest, Files: map[string]string{}}
	journal := filepath.Join(w.home(), "cleanup.json")
	if _, err := os.Lstat(journal); !os.IsNotExist(err) {
		if demandRead(journal, &p) != nil || p.Manifest != archive.Manifest || p.Files == nil {
			return p, errArchive
		}
		return p, nil
	}
	patch, err := w.reviewPatch()
	if err != nil {
		return p, err
	}
	if patch != "" {
		p.Files[filepath.Join("tree", w.FeatureRel, "runs", w.RunID, "review.diff")] = patch
	}
	entries, err := w.inventory(ctx)
	if err != nil || demandMapDigest(entries) != archive.Manifest {
		return p, errArchive
	}
	add := func(rel string, want string) error {
		files, err := demandFiles(filepath.Join(w.home(), rel))
		if err != nil || demandMapDigest(files) != want {
			return errArchive
		}
		for name, hash := range files {
			p.Files[filepath.Join(rel, name)] = hash
		}
		return nil
	}
	for key, sum := range w.Deps {
		if rel, ok := strings.CutPrefix(key, "dependency:"); ok {
			if !filepath.IsLocal(rel) || add(filepath.Join("tree", rel), sum) != nil {
				return p, errArchive
			}
		}
	}
	cache := filepath.Join(w.home(), "cache")
	dirs, err := os.ReadDir(cache)
	if err != nil && !os.IsNotExist(err) {
		return p, errArchive
	}
	for _, d := range dirs {
		name := d.Name()
		var intent map[string]string
		var files map[string]string
		if !d.IsDir() || !strings.HasPrefix(name, "phase-") || demandRead(filepath.Join(w.home(), name+".intent.json"), &intent) != nil || intent["dir"] != name || intent["task"] == "" ||
			demandRead(filepath.Join(w.home(), name+".json"), &files) != nil || add(filepath.Join("cache", name), demandMapDigest(files)) != nil {
			return p, errArchive
		}
	}
	return p, demandSave(journal, p)
}

func (w *demandWorkspace) checkPlan(ctx context.Context, a demandArchive, p demandCleanup) ([]demandArchiveItem, error) {
	patch := filepath.Join("tree", w.FeatureRel, "runs", w.RunID, "review.diff")
	if _, err := os.Lstat(filepath.Join(w.home(), patch)); !os.IsNotExist(err) {
		if h, err := demandFileHash(filepath.Join(w.home(), patch)); err != nil || p.Files[patch] != h {
			return nil, errArchive
		}
	}
	copy := *w
	copy.Deps = map[string]string{}
	// Validate remaining dependencies independently of the original full digest.
	for k := range w.Deps {
		if rel, ok := strings.CutPrefix(k, "dependency:"); ok {
			files, err := demandFiles(filepath.Join(w.Tree, rel))
			if err != nil {
				return nil, errArchive
			}
			for name, h := range files {
				if p.Files[filepath.Join("tree", rel, name)] != h {
					return nil, errArchive
				}
			}
			copy.Deps[k] = demandMapDigest(files)
		}
	}
	cache := filepath.Join(w.home(), "cache")
	if _, err := os.Lstat(cache); !os.IsNotExist(err) {
		files, err := demandFiles(cache)
		if err != nil {
			return nil, errArchive
		}
		for name, h := range files {
			if p.Files[filepath.Join("cache", name)] != h {
				return nil, errArchive
			}
		}
	}
	items, err := copy.inventory(ctx)
	if err != nil {
		return nil, err
	}
	expected := map[string]string{}
	for _, i := range a.Items {
		if !a.Deleted[i.Path] {
			expected[i.Path] = i.SHA
		}
	}
	for _, i := range items {
		if expected[i.Path] != i.SHA {
			return nil, errArchive
		}
	}
	return items, nil
}

func (w *demandWorkspace) cleanPlannedFiles(ctx context.Context, p demandCleanup) error {
	paths := make([]string, 0, len(p.Files))
	for rel := range p.Files {
		if !fs.ValidPath(rel) || !(strings.HasPrefix(rel, "cache/phase-") || strings.HasPrefix(rel, "tree/")) {
			return errArchive
		}
		paths = append(paths, rel)
	}
	// Remove links before their targets so partial cleanup never leaves a
	// dangling dependency link that cannot be re-verified.
	sort.Slice(paths, func(i, j int) bool {
		return strings.HasPrefix(p.Files[paths[i]], "link:") && !strings.HasPrefix(p.Files[paths[j]], "link:")
	})
	for _, rel := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(w.home(), rel)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			continue
		}
		want := p.Files[rel]
		if !demandClean(filepath.Dir(path)) {
			return errArchive
		}
		if target, ok := strings.CutPrefix(want, "link:"); ok {
			if link, err := os.Readlink(path); err != nil || link != target {
				return errArchive
			}
		} else if actual, err := demandFileHash(path); err != nil || actual != want {
			return errArchive
		}
		if os.Remove(path) != nil {
			return errArchive
		}
	}
	return nil
}
