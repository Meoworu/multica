package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestMaterialBasisContract(t *testing.T) {
	data, err := os.ReadFile("testdata/material-basis-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name     string
			Input    protocol.MaterialInput
			Basis    protocol.RequirementBasis
			Approval *protocol.MaterialApproval
			Files    map[string]string
			Expected struct {
				Integrity bool `json:"integrity_valid"`
				Approval  bool `json:"approval_valid"`
			}
		}
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, tc := range fixture.Cases {
		if tc.Name == "legacy-run" {
			continue
		}
		t.Run(tc.Name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			w := &demandWorkspace{demandIdentity: demandIdentity{Tree: root, PMO: tc.Input.PMO, Issue: tc.Input.TaskID}, RunID: tc.Input.RunID, FeatureRel: "specs/FD-7"}
			for p, content := range tc.Files {
				fakeDirectMember(t, root, p, content)
			}
			fakeDirectMember(t, root, filepath.Join("specs/FD-7/runs", tc.Input.RunID, "requirement-basis", tc.Basis.Revision+".json"), string(mustMaterialJSON(t, tc.Basis)))
			fakeDirectMember(t, root, filepath.Join("specs/FD-7/runs", tc.Input.RunID, "requirement-basis/current.json"), string(mustMaterialJSON(t, tc.Basis)))
			state := &protocol.MaterialState{Version: 2, Input: tc.Input, Basis: &tc.Basis, Approval: tc.Approval}
			_, err = w.verifyMaterialBasis(state, false)
			if (err == nil) != tc.Expected.Integrity {
				t.Fatal("integrity", err)
			}
			_, err = w.verifyMaterialBasis(state, true)
			if (err == nil) != tc.Expected.Approval {
				t.Fatal("approval", err)
			}
			state.Input.SourceRevision++
			if _, err = w.verifyMaterialBasis(state, false); err == nil {
				t.Fatal("accepted stale input")
			}
		})
	}
}

func mustMaterialJSON(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
