//go:build demandpreview

package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestDemandPreviewHandoff(t *testing.T) {
	base, source, c := demandFixture(t)
	c.Preview = true
	c.WorkspaceID = uuid.NewString()
	t.Setenv("MULTICA_DEMAND_PREVIEW", "1")
	t.Setenv("MULTICA_DEMAND_WORKSPACE_ID", c.WorkspaceID)
	d := &Daemon{}
	adapter := demandAdapter{member: previewDemandMember}
	var run, dir string
	for _, phase := range []string{"prepare", "materials", "specify", "plan", "tasks"} {
		c.Phase = phase
		c.Epoch++
		c.TaskID = uuid.NewString()
		if phase != "prepare" {
			c.Command = "execute"
		}
		w, unlock, e := openDemand(t.Context(), base, source, c)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = d.runDemandPhase(t.Context(), w, Task{Demand: c}, adapter); e != nil {
			t.Fatalf("%s: %v", phase, e)
		}
		unlock()
		if dir != "" && dir != w.Tree {
			t.Fatal("workspace switched")
		}
		if run != "" && run != w.RunID {
			t.Fatal("run changed")
		}
		run = w.RunID
		dir = w.Tree
		c.BaseSHA = w.BaseSHA
		c.RunID = run
		c.FeatureRel = w.FeatureRel
	}
	if run == "" {
		t.Fatal("missing registration")
	}
	feature := filepath.Join(dir, c.FeatureRel)
	for _, path := range []string{"spec.md", "plan.md", "tasks.md", "materials/fixture.png", "runs/" + run + "/state.json"} {
		if _, e := os.Stat(filepath.Join(feature, path)); e != nil {
			t.Fatal(e)
		}
	}
	fixtureWrite(t, filepath.Join(feature, "materials/fixture.md"), "tampered")
	c.Epoch++
	c.TaskID = uuid.NewString()
	w, unlock, e := openDemand(t.Context(), base, source, c)
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	if _, e = d.runDemandPhase(t.Context(), w, Task{Demand: c}, adapter); e == nil {
		t.Fatal("tampered materials accepted")
	}
	c.Command = "deliver"
	if _, e = d.runDemandPhase(t.Context(), w, Task{Demand: c}, adapter); e == nil {
		t.Fatal("preview attempted delivery")
	}
}
