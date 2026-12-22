package daemon

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestMaterialReviewUsesCurrentAttempt(t *testing.T) {
	for _, kind := range []string{"feishu-auth", "feishu-account", "feishu-account-empty", "ui-prompt", "stale", "saved"} {
		t.Run(kind, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			w := &demandWorkspace{demandIdentity: demandIdentity{Tree: root, Issue: fixtureIssue, PMO: "FD-7"}, FeatureRel: "specs/FD-7", RunID: fixtureRun}
			input := protocol.MaterialInput{TaskID: fixtureIssue, RunID: fixtureRun, PMO: "FD-7", SquadKind: "frontend", SourceRevision: 1, RequirementText: strings.Repeat("增加筛选条件", 700)}
			basis := protocol.RequirementBasis{Version: 2, TaskID: fixtureIssue, RunID: fixtureRun, PMO: "FD-7", SourceRevision: 1, RequirementText: input.RequirementText, Materials: []protocol.MaterialItem{}, Missing: []protocol.MaterialItem{}, HasBasis: true}
			empty := kind == "feishu-account-empty"
			if empty {
				kind = "feishu-account"
				input.RequirementText = ""
				basis.RequirementText = ""
				basis.HasBasis = false
			}
			basis.BasisDigest, _ = materialBasisDigest(basis)
			basis.Revision = basis.BasisDigest
			for _, name := range []string{"current", basis.Revision} {
				fakeDirectMember(t, root, filepath.Join(w.FeatureRel, "runs", fixtureRun, "requirement-basis", name+".json"), string(mustMaterialJSON(t, basis)))
			}
			old := `{"blockers":[{"kind":"feishu-auth","question":"old authorization"}]}`
			fakeDirectMember(t, root, filepath.Join(w.FeatureRel, "runs", fixtureRun, "materials-attempt.json"), old)
			manifest := w.FeatureRel + "/materials/" + fixtureRun + "/manifest.json"
			fakeDirectMember(t, root, manifest, "{}")
			blockers := []map[string]string{}
			if kind != "saved" {
				if kind == "feishu-account" {
					blockers = append(blockers, map[string]string{"kind": "ui-link", "question": "Missing UI"})
				}
				blockers = append(blockers, map[string]string{"kind": kind, "question": "Complete authorization or save UI, then check again"})
			}
			sourceRevision := "1"
			if kind == "stale" {
				sourceRevision = "0"
			}
			attempt := map[string]any{"runId": fixtureRun, "pmo": "FD-7", "sourceRevision": sourceRevision, "revision": fixtureRun, "manifestPath": manifest, "manifestDigest": demandDigest([]byte("{}")), "blockers": blockers}
			fakeDirectMember(t, root, w.FeatureRel+"/materials/latest-attempt.json", string(mustMaterialJSON(t, attempt)))
			evidence := map[string]any{}
			c := &protocol.DemandContext{TaskID: "execution", SourceRevision: 1, Materials: &protocol.MaterialState{Version: 2, Input: input}}
			if err := w.materialReview(c, evidence); err != nil {
				t.Fatal(err)
			}
			q := evidence["material_question"].(*protocol.MaterialQuestion)
			expectedKind := "materials-review"
			if empty {
				expectedKind = "feishu-account"
			}
			if q.Kind != expectedKind || len(q.Display) > 8192 || c.Materials.Approval != nil {
				t.Fatal(q)
			}
			wait, waiting := evidence["material_wait"].(*protocol.MaterialWait)
			if waiting != (kind == "feishu-auth" || kind == "feishu-account" || kind == "ui-prompt") {
				t.Fatal("stale waiting state", evidence)
			}
			if kind == "feishu-account" && (evidence["feishu_account"] != true || !strings.Contains(strings.Join(q.AvailableActions, ","), "answer") || wait.Reason != "feishu-account") {
				t.Fatal("partial basis must retain the optional account reply", evidence)
			}
			if kind == "ui-prompt" && wait.Reason != "ui-save" {
				t.Fatal(wait)
			}
		})
	}
}
