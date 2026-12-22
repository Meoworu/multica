package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestMaterialRecoveryScopeAndRetry(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &demandWorkspace{demandIdentity: demandIdentity{Tree: root, Issue: fixtureIssue, PMO: "FD-7", Branch: "FD-7"}, FeatureRel: "specs/FD-7", RunID: fixtureRun}
	c := &protocol.DemandContext{IssueID: fixtureIssue, RunID: fixtureRun, PMO: "FD-7", RoleKey: "materials", Materials: &protocol.MaterialState{Version: 2, Recovery: &protocol.MaterialRecovery{SafetyCheck: "clear"}}}
	for _, p := range []string{"spec.md", "plan.md", "runs/old/state.json", "materials/old.md"} {
		fakeDirectMember(t, root, "specs/FD-7/"+p, "original")
	}
	if err := w.recoverMaterialDirectory(c); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"spec.md", "plan.md", "runs/old/state.json"} {
		if data, err := os.ReadFile(filepath.Join(root, "specs/FD-7", p)); err != nil || string(data) != "original" {
			t.Fatal("non-material file changed", err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "specs/FD-7/materials/old.md")); !os.IsNotExist(err) {
		t.Fatal("old material survived", err)
	}
	fakeDirectMember(t, root, "specs/FD-7/materials/new.md", "new")
	if err := w.recoverMaterialDirectory(c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "specs/FD-7/materials/new.md")); err != nil {
		t.Fatal("retry deleted new materials", err)
	}
}

func TestMaterialRecoveryResumesJournalStages(t *testing.T) {
	for _, stage := range []string{"prepared", "cleaning", "cleaned", "recollecting", "completed"} {
		t.Run(stage, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			w := &demandWorkspace{demandIdentity: demandIdentity{Tree: root, Issue: fixtureIssue, PMO: "FD-7", Branch: "FD-7"}, FeatureRel: "specs/FD-7", RunID: fixtureRun}
			c := &protocol.DemandContext{RunID: fixtureRun, RoleKey: "materials", Materials: &protocol.MaterialState{Recovery: &protocol.MaterialRecovery{SafetyCheck: "clear"}}}
			operation := protocol.MaterialRecovery{OperationID: fixtureRun, TaskID: fixtureIssue, SourcePath: "specs/FD-7/materials", Stage: stage, SafetyCheck: "clear"}
			fakeDirectMember(t, root, "specs/FD-7/runs/"+fixtureRun+"/material-recovery.json", string(mustMaterialJSON(t, operation)))
			fakeDirectMember(t, root, "specs/FD-7/materials/current.md", "material")
			if err := w.recoverMaterialDirectory(c); err != nil {
				t.Fatal(err)
			}
			_, err = os.Stat(filepath.Join(root, "specs/FD-7/materials/current.md"))
			if (err == nil) != (stage == "cleaned" || stage == "recollecting" || stage == "completed") {
				t.Fatal("incorrect retry deletion", stage, err)
			}
		})
	}
}

func TestMaterialRecoveryReportsDeletionFailureAndCanResume(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires filesystem permission enforcement")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &demandWorkspace{demandIdentity: demandIdentity{Tree: root, Issue: fixtureIssue, PMO: "FD-7", Branch: "FD-7"}, FeatureRel: "specs/FD-7", RunID: fixtureRun}
	c := &protocol.DemandContext{RunID: fixtureRun, RoleKey: "materials", Materials: &protocol.MaterialState{Recovery: &protocol.MaterialRecovery{SafetyCheck: "clear"}}}
	fakeDirectMember(t, root, "specs/FD-7/spec.md", "original specification")
	fakeDirectMember(t, root, "specs/FD-7/materials/old.md", "old")
	directory := filepath.Join(root, "specs/FD-7/materials")
	if err := os.Chmod(directory, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(directory, 0700) })
	if err := w.recoverMaterialDirectory(c); err == nil || err == errMaterialOccupied {
		t.Fatal("real deletion error was hidden", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "specs/FD-7/spec.md")); err != nil || string(data) != "original specification" {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := w.recoverMaterialDirectory(c); err != nil {
		t.Fatal("recovery failed", err)
	}
}

func TestMaterialRecoveryRefusesUnsafeOrOccupiedDirectory(t *testing.T) {
	for _, kind := range []string{"occupied", "symlink", "refresh-lock", "unknown", "different-owner"} {
		t.Run(kind, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			w := &demandWorkspace{demandIdentity: demandIdentity{Tree: root, Issue: fixtureIssue, PMO: "FD-7", Branch: "FD-7"}, FeatureRel: "specs/FD-7", RunID: fixtureRun}
			c := &protocol.DemandContext{IssueID: fixtureIssue, RunID: fixtureRun, PMO: "FD-7", RoleKey: "materials", Materials: &protocol.MaterialState{Version: 2, Recovery: &protocol.MaterialRecovery{SafetyCheck: "clear"}}}
			fakeDirectMember(t, root, "specs/FD-7/materials/original.md", "original")
			switch kind {
			case "different-owner":
				fakeDirectMember(t, root, "specs/FD-7/runs/"+fixtureRun+"/state.json", `{"issue":"another-task"}`)
			case "occupied":
				c.Materials.Recovery.SafetyCheck = "occupied"
			case "unknown":
				c.Materials.Recovery = nil
			case "refresh-lock":
				fakeDirectMember(t, root, "specs/FD-7/materials/.refresh.lock", "{}")
			case "symlink":
				if err := os.Symlink(t.TempDir(), filepath.Join(root, "specs/FD-7/materials/link")); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.recoverMaterialDirectory(c); err == nil {
				t.Fatal("unsafe deletion accepted")
			}
			if _, err := os.Stat(filepath.Join(root, "specs/FD-7/materials/original.md")); err != nil {
				t.Fatal("unsafe preflight mutated materials", err)
			}
		})
	}
}

func TestMaterialRecoveryRejectsOtherRunInPhysicalDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &demandWorkspace{demandIdentity: demandIdentity{Tree: root, Issue: fixtureIssue, PMO: "FD-7"}, FeatureRel: "specs/FD-7", RunID: fixtureRun}
	c := &protocol.DemandContext{RunID: fixtureRun, RoleKey: "materials", Materials: &protocol.MaterialState{Recovery: &protocol.MaterialRecovery{SafetyCheck: "clear"}}}
	fakeDirectMember(t, root, "specs/FD-7/runs/11111111-1111-4111-8111-111111111111/state.json", "{}")
	fakeDirectMember(t, root, "specs/FD-7/materials/owned.md", "owned")
	if err := w.recoverMaterialDirectory(c); err != errMaterialOccupied {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "specs/FD-7/materials/owned.md")); err != nil || string(data) != "owned" {
		t.Fatal("deleted other run materials", err)
	}
	c.Materials.Recovery.ReleasedRunIDs = []string{"11111111-1111-4111-8111-111111111111"}
	if err := w.recoverMaterialDirectory(c); err != nil {
		t.Fatal("released run prevented recovery", err)
	}
	if _, err := os.Stat(filepath.Join(root, "specs/FD-7/materials/owned.md")); !os.IsNotExist(err) {
		t.Fatal("released material survived", err)
	}
}
