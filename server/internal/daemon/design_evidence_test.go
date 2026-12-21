package daemon

import (
	"github.com/multica-ai/multica/server/pkg/protocol"
	"path/filepath"
	"testing"
)

func TestDesignBinding(t *testing.T) {
	w := materialFixture(t)
	w.MaterialDigest = demandDigest([]byte("manifest"))
	w.UI = materialUI{State: "ready", SHA256: demandDigest([]byte("design")), Modules: []materialModule{{ModuleID: "A"}}}
	source := map[string]any{"manifestDigest": w.MaterialDigest, "items": []any{map[string]any{"id": "C", "moduleIds": []string{"A"}, "targets": []string{"button"}}}}
	save := func() { materialJSON(t, filepath.Join(w.Tree, w.FeatureRel, "acceptance-items.json"), source) }
	source["pendingQuestions"] = []string{"which?"}
	save()
	if w.checkCriteria() == nil {
		t.Fatal("pending question ignored")
	}
	delete(source, "pendingQuestions")
	source["manifestDigest"] = "stale"
	save()
	if w.checkCriteria() == nil {
		t.Fatal("source changed")
	}
	source["manifestDigest"] = w.MaterialDigest
	save()
	if e := w.checkCriteria(); e != nil {
		t.Fatal(e)
	}
	current := &protocol.DemandContext{TaskID: "current", RoleKey: "developer"}
	targets := []string{"button"}
	if _, e := w.designEvidence(current, targets); e == nil {
		t.Fatal("missing usage")
	}
	materialJSON(t, filepath.Join(w.runDir(), "flash-baseline.json"), map[string]any{"targets": map[string]any{"button": map[string]any{"designProofs": map[string]string{"current": "4ffa057134fa2dd8b8b885cd48c5189704052a71416ddc01459e190c83da3545"}, "designTaskId": "current", "designDigest": w.UI.SHA256}}})
	entry := map[string]any{"role": "developer", "taskId": "current", "moduleId": "A", "designDigest": w.UI.SHA256, "constraints": []string{"price below title"}, "targets": targets, "implementation": "button:1", "selfTest": "checked", "acceptanceIds": []string{"C"}}
	write := func() {
		materialJSON(t, filepath.Join(w.runDir(), "design-usage.json"), map[string]any{"runId": w.RunID, "entries": []any{entry}})
	}
	write()
	hash, e := w.designEvidence(current, targets)
	if e != nil || hash == "" {
		t.Fatal(e)
	}
	if _, e = w.designEvidence(&protocol.DemandContext{TaskID: "next", RoleKey: "senior"}, targets); e == nil {
		t.Fatal("stale writer")
	}
	if _, e = w.designEvidence(current, []string{"other"}); e != nil {
		t.Fatal("unrelated takeover blocked", e)
	}
	if !w.designUnchanged(hash) {
		t.Fatal("review mismatch")
	}
	entry["constraints"] = []string{"price above title"}
	write()
	if _, e = w.designEvidence(current, targets); e == nil {
		t.Fatal("replaced pre-write constraints")
	}
	entry["constraints"] = []string{"price below title"}
	entry["selfTest"] = "altered"
	write()
	if w.designUnchanged(hash) {
		t.Fatal("post-review replacement")
	}
	delete(entry, "constraints")
	write()
	if _, e = w.designEvidence(current, targets); e == nil {
		t.Fatal("missing constraints")
	}
}

func TestUIReviewBinding(t *testing.T) {
	w := materialFixture(t)
	c := &protocol.DemandContext{RoleKey: "ui-test"}
	if !w.uiReviewValid(c) {
		t.Fatal("initial UI test requires review")
	}
	dir := filepath.Join(w.Tree, w.FeatureRel)
	c.ReviewedSpec = materialJSON(t, filepath.Join(dir, "spec.md"), "spec")
	c.ReviewedBaseline = materialJSON(t, filepath.Join(dir, "acceptance-items.json"), map[string]any{"manifestDigest": "v", "items": []any{map[string]string{"id": "A"}}})
	w.UI.State = "none"
	w.MaterialDigest = "v"
	if !w.uiReviewValid(c) {
		t.Fatal("unchanged no-design review rejected")
	}
	materialJSON(t, filepath.Join(dir, "spec.md"), "other")
	if w.uiReviewValid(c) {
		t.Fatal("changed spec accepted")
	}
	materialJSON(t, filepath.Join(dir, "spec.md"), "spec")
	materialJSON(t, filepath.Join(dir, "acceptance-items.json"), map[string]any{"manifestDigest": "v", "items": []any{map[string]string{"id": "B"}}})
	if w.uiReviewValid(c) {
		t.Fatal("changed baseline accepted")
	}
}
