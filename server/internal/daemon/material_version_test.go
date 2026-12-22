package daemon

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestMaterialExecutionVersionOwnership(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ref, err := json.Marshal(localDirectoryRef{LocalPath: root, DaemonID: "fixture", ExecutionMode: "in_place"})
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{cfg: Config{LocalControl: true, DaemonID: "fixture"}}
	c := &protocol.DemandContext{Version: 1, Direct: true, TaskID: "task", WorkspaceID: "workspace", IssueID: "issue", ProjectID: "project", DaemonID: "fixture", ResourceID: "resource", PMO: "FD-7", Epoch: 1, Revision: 1}
	task := Task{ID: "task", WorkspaceID: "workspace", IssueID: "issue", ProjectID: "project", Demand: c, ProjectResources: []ProjectResourceData{{ID: "resource", ResourceType: "local_directory", ResourceRef: ref}}}
	if got, err := d.demandSource(task); err != nil || got != root {
		t.Fatalf("legacy: %s %v", got, err)
	}
	c.Materials = &protocol.MaterialState{Version: protocol.MaterialsInputVersion}
	if _, err := d.demandSource(task); err == nil {
		t.Fatal("new input accepted under legacy execution")
	}
	c.Version = protocol.MaterialsInputVersion
	if got, err := d.demandSource(task); err != nil || got != root {
		t.Fatalf("new: %s %v", got, err)
	}
	c.Materials = nil
	if _, err := d.demandSource(task); err == nil {
		t.Fatal("new execution accepted without new input")
	}
	c.Version = 99
	if _, err := d.demandSource(task); err == nil {
		t.Fatal("unknown execution accepted")
	}
}
