package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func materialFixture(t *testing.T) *demandWorkspace {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &demandWorkspace{demandIdentity: demandIdentity{PMO: "FD-7", Tree: root}, FeatureRel: "specs/FD-7", RunID: fixtureRun}
}
func materialJSON(t *testing.T, path string, v any) string {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	return demandDigest(b)
}
func TestMaterialWait(t *testing.T) {
	w := materialFixture(t)
	for _, kind := range []string{"feishu-account", "ui-link", "feishu-auth", "network"} {
		id := w.PMO
		if kind == "feishu-auth" {
			id = demandDigest([]byte("doc"))
		}
		b := []map[string]string{{"kind": kind, "question": "please confirm", "sourceId": id}}
		src := w.FeatureRel + "/materials/" + fixtureIssue + "/manifest.json"
		data := map[string]any{"pmo": w.PMO, "runId": w.RunID, "revision": fixtureIssue, "blockers": b, "ui": map[string]string{"state": "needs-link"}, "materials": []any{map[string]string{"source": "doc", "status": "denied", "errorCode": "feishu-auth"}}}
		if kind == "feishu-account" {
			data["ui"] = map[string]string{"state": "needs-account"}
			data["materials"] = []any{}
		}
		sum := materialJSON(t, filepath.Join(w.Tree, src), data)
		data["manifestDigest"] = sum
		data["sourceManifestPath"] = src
		data["usable"] = false
		materialJSON(t, filepath.Join(w.runDir(), "materials-attempt.json"), data)
		latest := filepath.Join(w.Tree, w.FeatureRel, "materials/latest-attempt.json")
		materialJSON(t, latest, data)
		if _, _, e := w.waitingMaterial("different"); e == nil {
			t.Fatal("accepted substituted question")
		}
		got, account, e := w.waitingMaterial("please confirm")
		if kind == "network" {
			if e == nil {
				t.Fatal("network failure is not human input")
			}
		} else if got != sum || e != nil || account != (kind == "feishu-account") {
			t.Fatal(got, e)
		}
		data["manifestDigest"] = "wrong"
		materialJSON(t, latest, data)
		if _, _, e := w.waitingMaterial("please confirm"); e == nil {
			t.Fatal("accepted stale attempt")
		}
	}
}

func TestMaterialArchive(t *testing.T) {
	w := materialFixture(t)
	prefix := w.FeatureRel + "/materials/" + fixtureIssue + "/"
	file := func(name string) map[string]string {
		path := prefix + name
		return map[string]string{"path": path, "sha256": materialJSON(t, filepath.Join(w.Tree, path), name)}
	}
	doc := file("prd.md")
	doc["origin"], doc["role"], doc["status"] = "pmo-prd", "primary", "ready"
	ui := map[string]any{"status": "not-applicable"}
	publish := func() {
		src := map[string]any{"revision": fixtureIssue, "runId": fixtureRun, "pmo": "FD-7", "materials": []any{doc}, "ui": ui}
		hash := materialJSON(t, filepath.Join(w.Tree, prefix+"manifest.json"), src)
		src["usable"] = true
		src["manifestDigest"] = hash
		src["sourceManifestPath"] = prefix + "manifest.json"
		materialJSON(t, filepath.Join(w.runDir(), "materials.json"), src)
		materialJSON(t, filepath.Join(w.Tree, w.FeatureRel, "materials/latest-attempt.json"), src)
	}
	publish()
	if w.materials() == nil {
		t.Fatal("missing no-design decision accepted")
	}
	ui["state"] = "none"
	ui["decisionRef"] = demandDigest([]byte("no"))
	publish()
	if e := w.materials(); e != nil {
		t.Fatal(e)
	}
	w.TechDocURL = "https://example.feishu.cn/docx/tech"
	if w.materials() == nil {
		t.Fatal("primary fallback")
	}
	w.TechDocURL = ""
	w.SourceRevision = 2
	if w.materials() == nil {
		t.Fatal("stale version")
	}
	w.SourceRevision = 0
	raw := file("ui.json")
	module := map[string]string{"moduleId": "one"}
	files := []map[string]string{file("ui/index.md")}
	for field, name := range map[string]string{"designRef": "preview.png", "frameRef": "frame.png", "nodesRef": "nodes.json", "promptRef": "prompt.md"} {
		a := file("ui/module-1/" + name)
		files = append(files, a)
		module[field] = a["path"]
	}
	ui = map[string]any{"status": "needs-verification", "state": "ready", "required": true, "revision": "rev", "figmaKey": "key", "figmaVersion": "v", "modules": []any{module}, "files": files, "path": raw["path"], "sha256": raw["sha256"]}
	publish()
	if e := w.materials(); e != nil {
		t.Fatal(e)
	}
	fakeDirectMember(t, w.Tree, module["promptRef"], "corrupted")
	if w.materials() == nil {
		t.Fatal("prompt corruption accepted")
	}
	module["promptRef"] = "../bad"
	publish()
	if w.materials() == nil {
		t.Fatal("invalid path accepted")
	}
}
