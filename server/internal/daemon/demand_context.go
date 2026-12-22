package daemon

import (
	"context"
	"errors"
	"io/fs"

	"os"
	"path/filepath"
	"reflect"
	"strconv"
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
	if c.Materials != nil && e == nil {
		entries = nil
		entry, e := os.Stat(filepath.Join(runs, c.RunID))
		if e != nil || !entry.IsDir() {
			return errRun
		}
		entries = append(entries, fs.FileInfoToDirEntry(entry))
	}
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

	return nil
}

// The producer returns directory and featureDirectory to its caller, but
// stores only relative manifest paths in materials.json. Registration in
// state.json and the verified checkout are authoritative for the root.
func (w *demandWorkspace) materials() error {
	if w.MaterialState != nil {
		_, err := w.verifyMaterialBasis(w.MaterialState, true)
		return err
	}
	type item struct {
		Status, Path, SHA256, Role, Kind, Origin, Source string
		Required                                         bool
		Roles                                            []struct{ Origin, Role string }
		Decision                                         struct{ Reason string }
	}
	type manifest struct {
		RunID, PMO, Revision, ManifestDigest, SourceManifestPath, Directory, FeatureDirectory string
		Usable                                                                                bool
		Materials, ImageAssets                                                                []item
		UI                                                                                    materialUI
		SourceRevision                                                                        string
		Blockers                                                                              []any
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
	local := len(src.Materials) == 1 && src.Materials[0].Origin == "local"
	if len(src.Blockers) != 0 || len(m.Blockers) != 0 || !reflect.DeepEqual(src.UI, m.UI) || src.UI.verify(prefix, local, check) != nil {
		return errRun
	}
	if !local && (src.RunID != w.RunID || m.Revision == "" || !reflect.DeepEqual(src.Materials, m.Materials) || w.SourceRevision > 0 && src.SourceRevision != strconv.FormatInt(w.SourceRevision, 10)) {
		return errRun
	}
	if local && w.SourceRevision > 0 {
		return errRun
	}
	primary, prd := false, local
	for _, doc := range src.Materials {
		if doc.Origin == "pmo-prd" || doc.Origin == "pmo-lookup" && doc.Source == "get_lark_url" {
			prd = doc.Required || doc.Status == "ready"
		}
		for _, role := range doc.Roles {
			if doc.Required && role.Origin == "pmo-prd" && role.Role == "supplemental" {
				prd = true
			}
		}
	}
	for _, i := range append(src.Materials, src.ImageAssets...) {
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
			if w.TechDocURL != "" && (i.Origin != "tech-doc" || i.Source != w.TechDocURL) || w.TechDocURL == "" && i.Origin == "tech-doc" {
				return errRun
			}
			primary = true
		}
	}
	if !primary || !prd {
		return errRun
	}
	for _, name := range []string{"current", "latest-attempt", "current-tech-doc-only", "latest-attempt-tech-doc-only"} {
		rel := base + name + ".json"
		path := filepath.Join(w.Tree, rel)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			if !local && name == "latest-attempt" {
				return errRun
			}
			continue
		}
		var index manifest
		if demandRead(path, &index) != nil || !index.Usable || index.RunID != w.RunID || index.PMO != w.PMO || index.Revision != m.Revision || index.ManifestDigest != m.ManifestDigest {
			return errRun
		}
		h, err := demandFileHash(path)
		if err != nil {
			return errRun
		}
		files[rel] = h
	}
	w.Materials = files
	w.UI = src.UI
	w.MaterialDigest = m.ManifestDigest
	return nil
}

// Never overwrite project ignore rules or trust a symlink into another checkout.
func (w *demandWorkspace) checkSpecs(ctx context.Context, create bool) error {
	if tracked, e := w.git(ctx, "ls-files", "--", "specs"); e != nil || tracked != "" {
		return errors.New("tracked_specs")
	}
	specs := filepath.Join(w.Tree, "specs")
	if create {
		if e := os.Mkdir(specs, 0700); e != nil && !os.IsExist(e) {
			return errRun
		}
	}
	if !demandClean(specs) {
		return errRun
	}
	ignored := func() bool {
		for _, probe := range []string{"specs/" + w.PMO + "/runs/check/state.json", "specs/" + w.PMO + "/spec.md", "specs/.history/" + w.PMO + "/probe.png"} {
			if _, e := w.git(ctx, "check-ignore", "-q", "--", probe); e != nil {
				return false
			}
		}
		paths, e := w.git(ctx, "ls-files", "--others", "--exclude-standard", "--", "specs")
		return e == nil && paths == ""
	}
	if !ignored() && create {
		f, e := os.OpenFile(filepath.Join(specs, ".gitignore"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return errors.New("specs_not_ignored")
		}
		_, e = f.WriteString("*\n")
		if f.Close() != nil || e != nil {
			return errRun
		}
	}
	if !ignored() {
		return errors.New("specs_not_ignored")
	}
	return nil
}

func (w *demandWorkspace) prepareMaterials(ctx context.Context, c *protocol.DemandContext, ev map[string]any) (map[string]string, error) {
	w.FeatureRel = filepath.Join("specs", w.PMO)
	if c.Materials != nil {
		if err := w.checkSpecs(ctx, c.RoleKey == "materials"); err != nil {
			return nil, err
		}
		if c.RoleKey == "materials" && !c.Materials.HandedOff {
			if err := w.recoverMaterialDirectory(c); err != nil {
				return nil, err
			}
		}
		if err := w.reconcileRun(c); err != nil {
			return nil, err
		}
		if c.RoleKey != "materials" {
			if err := w.materials(); err != nil {
				return nil, err
			}
		}
		return map[string]string{"QSPEC_MULTICA_WORKSPACE": w.Tree, "QSPEC_MULTICA_FEATURE": filepath.Join(w.Tree, w.FeatureRel), "QSPEC_MULTICA_ISSUE": w.Issue, "QSPEC_MULTICA_BRANCH": w.Branch, "QSPEC_MULTICA_PMO": w.PMO, "QSPEC_MULTICA_RUN": w.RunID}, nil
	}
	feature := filepath.Join(w.Tree, w.FeatureRel)
	specs := filepath.Dir(feature)
	_, statErr := os.Lstat(feature)
	// Inspect a conflicting run before changing ignore rules.
	if c.RunID != "" || c.Choice != "" || os.IsNotExist(statErr) {
		if e := w.checkSpecs(ctx, c.RunID == "" && c.RoleKey == "materials"); e != nil {
			return nil, e
		}
	} else if !demandClean(feature) {
		return nil, errRun
	}
	dirs, e := os.ReadDir(specs)
	if e != nil {
		return nil, e
	}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), w.PMO+"-") {
			return nil, errRun
		}
	}
	env := map[string]string{"QSPEC_MULTICA_WORKSPACE": w.Tree, "QSPEC_MULTICA_FEATURE": feature, "QSPEC_MULTICA_ISSUE": w.Issue, "QSPEC_MULTICA_BRANCH": w.Branch, "QSPEC_MULTICA_PMO": w.PMO}
	if w.reconcileRun(c) == nil {
		if e := w.checkSpecs(ctx, false); e != nil {
			return nil, e
		}
		if c.RoleKey != "materials" && w.materials() != nil {
			return nil, errRun
		}
		if c.RoleKey == "materials" && c.Choice == "fresh" && demandUUID.MatchString(c.OldRun) {
			env["QSPEC_MULTICA_FRESH_FROM"] = c.OldRun
		}
		env["QSPEC_MULTICA_RUN"] = w.RunID
		return env, nil
	}
	if c.RunID != "" || c.RoleKey != "materials" {
		return nil, errors.New("missing_or_conflicting_run")
	}
	env["QSPEC_MULTICA_RUN"] = "new"
	_, e = os.Lstat(feature)
	exists := e == nil
	if !exists && !os.IsNotExist(e) {
		return nil, errRun
	}
	if !exists && c.Choice == "" {
		return env, nil
	}
	source := feature
	history := filepath.Join(specs, ".history", w.PMO, c.OldRun)
	if c.Choice != "" {
		if !demandUUID.MatchString(c.OldRun) || !demandUUID.MatchString(c.OldIssue) || (c.Choice != "fresh" && c.Choice != "reuse") {
			return nil, errRun
		}
		if !exists {
			source = history
		}
	}
	runs := filepath.Join(source, "runs")
	if !demandClean(runs) {
		return nil, errRun
	}
	entries, e := os.ReadDir(runs)
	if e != nil || len(entries) != 1 || !entries[0].IsDir() {
		return nil, errRun
	}
	id := entries[0].Name()
	var old struct{ Issue, Project, PMO, RunID string }
	if !demandUUID.MatchString(id) || demandRead(filepath.Join(runs, id, "state.json"), &old) != nil || old.RunID != id || old.PMO != w.PMO || old.Project != w.Tree || !demandUUID.MatchString(old.Issue) || old.Issue == w.Issue {
		return nil, errRun
	}
	if c.Choice == "" {
		ev["old_issue"] = old.Issue
		ev["old_run"] = id
		return nil, errors.New("materials_conflict")
	}
	if c.OldIssue != old.Issue || c.OldRun != id {
		return nil, errRun
	}
	if exists {
		for _, dir := range []string{filepath.Join(specs, ".history"), filepath.Dir(history)} {
			if e = os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
				return nil, errRun
			}
			if !demandClean(dir) {
				return nil, errRun
			}
		}
		if _, e = os.Lstat(history); !os.IsNotExist(e) || os.Rename(feature, history) != nil {
			return nil, errRun
		}
	}
	if c.Choice == "reuse" {
		env["QSPEC_MULTICA_REUSE"] = id
	}
	return env, nil
}
