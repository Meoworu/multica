package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errRun = errors.New("run_conflict")

func (w *demandWorkspace) runDir() string {
	return filepath.Join(w.Tree, w.FeatureRel, "runs", w.RunID)
}
func (w *demandWorkspace) reconcileRun(c *protocol.DemandContext) error {
	specs := filepath.Join(w.Tree, "specs")
	if !demandClean(specs) {
		return errRun
	}
	dirs, e := os.ReadDir(specs)
	if e != nil {
		return errRun
	}
	var rel string
	for _, d := range dirs {
		if d.Name() == c.PMO || strings.HasPrefix(d.Name(), c.PMO+"-") {
			if !d.IsDir() || rel != "" {
				return errRun
			}
			rel = filepath.Join("specs", d.Name())
		}
	}
	if rel == "" || w.FeatureRel != "" && w.FeatureRel != rel || c.FeatureRel != "" && c.FeatureRel != rel {
		return errRun
	}
	runs := filepath.Join(w.Tree, rel, "runs")
	if !demandClean(runs) {
		return errRun
	}
	entries, e := os.ReadDir(runs)
	if e != nil || len(entries) != 1 || !entries[0].IsDir() {
		return errRun
	}
	id := entries[0].Name()
	if !demandUUID.MatchString(id) || w.RunID != "" && id != w.RunID || c.RunID != "" && id != c.RunID {
		return errRun
	}
	var state struct {
		Issue, Project, Branch, PMO, RunID string
		Legacy                             string `json:"run_id"`
	}
	if demandRead(filepath.Join(runs, id, "state.json"), &state) != nil || state.RunID != id || state.Legacy != "" && state.Legacy != id || state.Branch != w.Branch || state.PMO != c.PMO || state.Project != w.Tree || state.Issue != w.Issue {
		return errRun
	}
	w.RunID = id
	w.FeatureRel = rel
	w.Registering = false
	return w.save()
}

// The producer returns directory and featureDirectory to its caller, but
// stores only relative manifest paths in materials.json. Registration in
// state.json and the verified checkout are authoritative for the root.
func (w *demandWorkspace) materials() error {
	type item struct {
		Status, Path, SHA256, Role, Kind string
		Required                         bool
		Decision                         struct{ Reason string }
	}
	type manifest struct {
		RunID, PMO, Revision, ManifestDigest, SourceManifestPath, Directory, FeatureDirectory string
		Usable                                                                                bool
		Materials, ImageAssets                                                                []item
		UI                                                                                    item
	}
	var m, src manifest
	if demandRead(filepath.Join(w.runDir(), "materials.json"), &m) != nil || !m.Usable || m.RunID != w.RunID || m.PMO != w.PMO ||
		(m.FeatureDirectory != "" && m.FeatureDirectory != w.FeatureRel) || (m.Directory != "" && m.Directory != filepath.Join(w.Tree, w.FeatureRel)) {
		return errRun
	}
	base := w.FeatureRel + "/materials/"
	prefix := base
	if m.Revision != "" {
		if !demandUUID.MatchString(m.Revision) {
			return errRun
		}
		prefix += m.Revision + "/"
	}
	files := map[string]string{}
	check := func(rel, sum string) error {
		if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || !strings.HasPrefix(rel, prefix) {
			return errRun
		}
		h, e := demandFileHash(filepath.Join(w.Tree, rel))
		if e != nil || h != sum {
			return errRun
		}
		files[rel] = sum
		return nil
	}
	if m.SourceManifestPath != prefix+"manifest.json" || check(m.SourceManifestPath, m.ManifestDigest) != nil ||
		demandRead(filepath.Join(w.Tree, m.SourceManifestPath), &src) != nil || src.PMO != w.PMO || src.Revision != m.Revision || len(src.Materials) == 0 {
		return errRun
	}
	primary := false
	for _, i := range append(append(src.Materials, src.ImageAssets...), src.UI) {
		if i.Status == "skipped" || i.Status == "skipped-with-reason" {
			if strings.TrimSpace(i.Decision.Reason) == "" {
				return errRun
			}
			continue
		}
		if !i.Required && i.Path == "" {
			continue
		}
		if (i.Status != "ready" && i.Status != "needs-verification") || check(i.Path, i.SHA256) != nil {
			return errRun
		}
		if i.Role == "primary" && i.Kind != "lookup" && i.Status == "ready" {
			primary = true
		}
	}
	if !primary {
		return errRun
	}
	for _, name := range []string{"current", "latest-attempt", "current-tech-doc-only", "latest-attempt-tech-doc-only"} {
		rel := base + name + ".json"
		path := filepath.Join(w.Tree, rel)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			continue
		}
		var index manifest
		if demandRead(path, &index) != nil || index.RunID != w.RunID || index.PMO != w.PMO || index.Revision != m.Revision || index.ManifestDigest != m.ManifestDigest {
			return errRun
		}
		h, err := demandFileHash(path)
		if err != nil {
			return errRun
		}
		files[rel] = h
	}
	if w.Materials != nil {
		if demandMapDigest(files) != demandMapDigest(w.Materials) {
			return errRun
		}
		return nil
	}
	w.Materials = files
	return w.save()
}

func (w *demandWorkspace) memberEnv(c *protocol.DemandContext) (map[string]string, error) {
	env := map[string]string{"QSPEC_MULTICA_WORKSPACE": w.Tree, "QSPEC_MULTICA_ISSUE": w.Issue, "QSPEC_MULTICA_PMO": w.PMO, "QSPEC_MULTICA_BRANCH": w.Branch}
	if w.Registering || c.RunID != "" || w.RunID != "" {
		if err := w.reconcileRun(c); err != nil {
			return nil, err
		}
		if c.Phase != "materials" && w.materials() != nil {
			return nil, errRun
		}
		env["QSPEC_MULTICA_FEATURE"] = filepath.Join(w.Tree, w.FeatureRel)
		env["QSPEC_MULTICA_RUN"] = w.RunID
	} else {
		if c.Phase != "materials" {
			return nil, errRun
		}
		w.Registering = true
		if e := w.save(); e != nil {
			return nil, e
		}
		env["QSPEC_MULTICA_RUN"] = "new"
	}
	return env, nil
}

type demandMember func(context.Context, Task, string, map[string]string) (map[string]any, error)

func (w *demandWorkspace) execute(ctx context.Context, t Task, member demandMember) (map[string]any, error) {
	c := t.Demand
	env, e := w.memberEnv(c)
	if e != nil {
		return nil, e
	}
	if c.Phase == "implement" || c.Phase == "automation" || c.Phase == "changed_lines" {
		if e = w.dependencies(ctx); e != nil {
			return nil, e
		}
	}
	t.AuthToken = ""
	t.RemoteMCPDaemonToken = ""
	t.AppsGatewayToken = ""
	evidence, e := member(ctx, t, w.Tree, env)
	if w.verify(ctx) != nil {
		return nil, errOwnership
	}
	if c.Phase == "materials" {
		if w.reconcileRun(c) != nil {
			return nil, errRun
		}
		if e == nil && w.materials() != nil {
			return nil, fmt.Errorf("materials_invalid")
		}
	}
	return evidence, e
}
