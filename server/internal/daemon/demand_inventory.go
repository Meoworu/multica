package daemon

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func (w *demandWorkspace) inventory(ctx context.Context) ([]demandArchiveItem, error) {
	var action demandAction
	if demandRead(filepath.Join(w.home(), "delivery.json"), &action) != nil || action.Status != "verified" || action.Pushed != w.Head || w.verify(ctx) != nil {
		return nil, errArchive
	}
	if _, e := w.git(ctx, "diff", "--quiet", w.Head, "--"); e != nil {
		return nil, errArchive
	}
	if _, e := w.git(ctx, "diff", "--cached", "--quiet", w.Head, "--"); e != nil {
		return nil, errArchive
	}
	tracked, e := w.git(ctx, "ls-files", "-z")
	if e != nil {
		return nil, errArchive
	}
	known := map[string]bool{".git": true}
	for _, p := range strings.Split(tracked, "\x00") {
		known[p] = true
	}
	var entries []demandArchiveItem
	err := filepath.WalkDir(w.Tree, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, e := filepath.Rel(w.Tree, path)
		if e != nil {
			return e
		}
		if known[rel] {
			return nil
		}
		if d.IsDir() {
			if want, ok := w.Deps["dependency:"+rel]; ok {
				files, e := demandFiles(path)
				if e != nil || demandMapDigest(files) != want {
					return errArchive
				}
				return filepath.SkipDir
			}
			return nil
		}
		if path == filepath.Join(w.runDir(), "review.diff") && d.Type().IsRegular() {
			return nil // verified separately against the review or recovery journal
		}
		if !d.Type().IsRegular() || !demandArtifact(w, rel) {
			return errArchive
		}
		st, e := os.Lstat(path)
		if e != nil || st.Size() > 100<<20 {
			return errArchive
		}
		hash, e := demandFileHash(path)
		if e != nil || (w.Materials[rel] != "" && w.Materials[rel] != hash) {
			return errArchive
		}
		entries = append(entries, demandArchiveItem{rel, hash, st.Size()})
		return nil
	})
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, err
}
