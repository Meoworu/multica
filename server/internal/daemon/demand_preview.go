//go:build demandpreview

package daemon

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// This synthetic member exists only in isolated preview builds. It never
// accepts a prompt, launches a provider or dispatches a network action.
func previewDemandMember(ctx context.Context, t Task, tree string, env map[string]string) (map[string]any, error) {
	c := t.Demand
	if !c.Preview || !demandPreviewEnabled(c.WorkspaceID) || ctx.Err() != nil {
		return nil, errOwnership
	}
	rel := "specs/" + c.PMO
	dir := filepath.Join(tree, rel)
	if env["QSPEC_MULTICA_RUN"] == "new" {
		if c.Phase != "materials" {
			return nil, errRun
		}
		for _, name := range []string{"specs", rel, rel + "/runs", rel + "/materials"} {
			if _, e := demandDir(filepath.Join(tree, name)); e != nil {
				return nil, e
			}
		}
		runs := filepath.Join(dir, "runs")
		entries, e := os.ReadDir(runs)
		if e != nil || len(entries) != 0 {
			return nil, errRun
		}
		id := uuid.NewString()
		run, e := demandDir(filepath.Join(runs, id))
		if e != nil {
			return nil, e
		}
		if e = demandSave(filepath.Join(run, "state.json"), map[string]string{"issue": c.IssueID, "project": tree, "pmo": c.PMO, "branch": c.Branch, "runId": id}); e != nil {
			return nil, e
		}
		data := []byte("Synthetic preview material\n")
		png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
		files := []map[string]any{}
		for i, name := range []string{"fixture.md", "fixture.png"} {
			if i == 1 {
				data = png
			}
			p := rel + "/materials/" + name
			if e = writeDemandPreview(filepath.Join(tree, p), data); e != nil {
				return nil, e
			}
			files = append(files, map[string]any{"required": true, "status": "ready", "role": "primary", "path": p, "sha256": demandDigest(data)})
		}
		path := rel + "/materials/manifest.json"
		if e = demandSave(filepath.Join(tree, path), map[string]any{"runId": id, "pmo": c.PMO, "materials": files}); e != nil {
			return nil, e
		}
		sum, e := demandFileHash(filepath.Join(tree, path))
		if e != nil {
			return nil, e
		}
		if e = demandSave(filepath.Join(run, "materials.json"), map[string]any{"runId": id, "pmo": c.PMO, "usable": true, "directory": dir, "featureDirectory": rel, "sourceManifestPath": path, "manifestDigest": sum}); e != nil {
			return nil, e
		}
	} else if c.Phase != "materials" {
		name := map[string]string{"specify": "spec.md", "plan": "plan.md", "tasks": "tasks.md"}[c.Phase]
		if name == "" || !demandClean(dir) {
			return nil, errRun
		}
		if e := writeDemandPreview(filepath.Join(dir, name), []byte("Synthetic preview: "+c.PMO+" "+c.Phase+"\n")); e != nil {
			return nil, e
		}
	}
	return map[string]any{"preview": true}, nil
}
func writeDemandPreview(path string, body []byte) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(e, os.ErrExist) {
		if sum, err := demandFileHash(path); err == nil && sum == demandDigest(body) {
			return nil
		}
	}
	if e != nil {
		return e
	}
	_, e = f.Write(body)
	return errors.Join(e, f.Close())
}
func demandPreviewEnabled(workspace string) bool {
	return workspace != "" && os.Getenv("MULTICA_DEMAND_PREVIEW") == "1" && os.Getenv("MULTICA_DEMAND_WORKSPACE_ID") == workspace
}
func demandCapabilities(base []string) []string {
	if demandPreviewEnabled(os.Getenv("MULTICA_DEMAND_WORKSPACE_ID")) {
		return append(base, "demand_workspace_preview_v1")
	}
	return base
}
