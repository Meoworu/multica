package service

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise an external pack without introducing a cross-repository build dependency.
func TestDemandGeneratedPackage(t *testing.T) {
	dir := os.Getenv("MULTICA_TEST_DEMAND_PACK")
	if dir == "" {
		t.Skip("requires isolated generated package")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	manifest, err := root.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m ResourceManifest
	if err = json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	var files []ResourceFile
	for name := range m.Files {
		if !fs.ValidPath(name) {
			t.Fatal(name)
		}
		content, err := root.ReadFile(filepath.FromSlash(name))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, ResourceFile{Path: name, Mode: "100644", Content: content})
	}
	p, err := ParseResourcePackage(manifest, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Workflows) == 0 {
		for _, squad := range p.Squads {
			if squad.SupportsMaterialConfirmation() {
				for _, agent := range p.Agents {
					if agent.Key == "planning" && strings.Contains(agent.Instructions, "frontend_confirmation_v1") {
						return
					}
				}
			}
		}
	}
	if len(p.Workflows) != 1 {
		t.Fatal("missing workflow")
	}
	for _, flow := range p.Workflows {
		if !validDemandWorkflow(flow) || flow.Workflow != "pmo-flash" || len(flow.RequiredCapabilities) == 0 {
			t.Fatal("unexpected workflow")
		}
		t.Log(flow.Version, len(files))
	}
}
