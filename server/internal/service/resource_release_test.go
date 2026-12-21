package service

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/skill"
	"os"
	"path/filepath"
	"testing"
)

// TestResourceRelease validates the optional external v1 acceptance fixture without running any package code.
func TestResourceRelease(t *testing.T) {
	dir := os.Getenv("MULTICA_TEST_RESOURCE_RELEASE")
	if dir == "" {
		t.Skip("no acceptance release provided")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest ResourceManifest
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	var files []ResourceFile
	for path := range manifest.Files {
		if !skill.IsSafeFilePath(path) {
			t.Fatal("unsafe fixture path")
		}
		b, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, ResourceFile{path, "100644", b})
	}
	p, err := ParseResourcePackage(raw, files)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range p.Agents {
		n += len(a.Skills)
	}
	if len(p.Files) != len(manifest.Files) || len(p.Skills) != 29 || len(p.Agents) != 14 || n != 44 || len(p.Squads) != 2 || len(p.Workflows) != 0 || p.Squads[0].Handoff != "direct" || p.Squads[1].Handoff != "direct" {
		t.Fatalf("unexpected release: files=%d skills=%d agents=%d bindings=%d squads=%d workflows=%d",
			len(p.Files), len(p.Skills), len(p.Agents), n, len(p.Squads), len(p.Workflows))
	}
}
