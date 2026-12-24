package daemon

import (
	"context"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (w *demandWorkspace) generalInputs() (string, error) {
	return w.generalInputHashes(&protocol.GeneralDocs{})
}

func (w *demandWorkspace) generalInputHashes(docs *protocol.GeneralDocs) (string, error) {
	root := filepath.Join(w.Tree, w.FeatureRel)
	if !demandClean(root) {
		return "", errRun
	}
	sums := map[string]string{}
	err := filepath.WalkDir(root, func(path string, ent fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ent.IsDir() {
			return nil
		}
		if !ent.Type().IsRegular() {
			return errCandidate
		}
		name, e := filepath.Rel(root, path)
		if e != nil {
			return e
		}
		sums[name], e = demandFileHash(path)
		return e
	})
	if err != nil {
		return "", err
	}
	docs.Spec = sums["spec.md"]
	plan, _ := json.Marshal([]string{sums["plan.md"], sums["tasks.md"], sums["analysis.md"]})
	docs.Plan = demandDigest(plan)
	data, _ := json.Marshal(sums)
	return demandDigest(data), nil
}

func (w *demandWorkspace) generalSnapshot(ctx context.Context) (ev protocol.GeneralEvidence, err error) {
	if _, err = prepareDirect(ctx, w.Tree, w.Branch, w.BaseSHA); err != nil {
		return
	}
	if _, err = w.git(ctx, "diff", "--cached", "--quiet", "HEAD", "--"); err != nil {
		return ev, errCandidate
	}
	git, closeIndex, e := w.workflowIndex(ctx)
	if e != nil {
		return ev, e
	}
	defer closeIndex()
	if _, err = git("add", "-A", "--", ".", ":(exclude)"+w.FeatureRel); err != nil {
		return
	}
	names, e := git("diff", "--cached", "--name-only", "--no-renames", "-z", w.BaseSHA, "--")
	if e != nil {
		return ev, errCandidate
	}
	for _, name := range splitGitPaths(names) {
		if strings.HasPrefix(name, "specs/") || strings.HasPrefix(name, ".env") || name == ".specify/feature.json" || !filepath.IsLocal(name) {
			return ev, errCandidate
		}
	}
	ev.Tree, e = git("write-tree")
	if e != nil || !demandHex.MatchString(ev.Tree) {
		return ev, errCandidate
	}
	ev.Diff, e = w.candidateDiff(ctx, ev.Tree)
	if e != nil {
		return ev, errCandidate
	}
	if ev.Diff != "" {
		ev.DiffBytes = len(ev.Diff)
		ev.DiffDigest = demandDigest([]byte(ev.Diff))
	}
	ev.Inputs, err = w.generalInputHashes(&ev.Docs)
	return
}
