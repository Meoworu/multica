package service

import (
	"bytes"
	"testing"

	"github.com/multica-ai/multica/server/internal/service/resourcetest"
)

func TestResourcePackage(t *testing.T) {
	for _, v := range []resourcetest.Variant{resourcetest.Multi, resourcetest.Single, resourcetest.ScriptUpdate, resourcetest.BadDigest} {
		fixture := resourcetest.Build(v)
		var files []ResourceFile
		for k, b := range fixture.Files {
			files = append(files, ResourceFile{k, "100644", b})
		}
		pkg, err := ParseResourcePackage(fixture.Manifest, files)
		if v == resourcetest.BadDigest {
			if err == nil {
				t.Fatal("digest")
			}
			continue
		}
		if err != nil || len(pkg.Skills) != 1 || !bytes.Equal(pkg.Files[resourcetest.Script], fixture.Files[resourcetest.Script]) {
			t.Fatalf("bad package %v", err)
		}
		invalid := func(raw []byte, items []ResourceFile) {
			t.Helper()
			if _, err := ParseResourcePackage(raw, items); err == nil {
				t.Fatal("accepted invalid package")
			}
		}
		invalid(append([]byte(`{"files":{},`), fixture.Manifest[1:]...), files)
		invalid(fixture.Manifest, files[1:])
		invalid(fixture.Manifest, append(files, files[0]))
		for _, name := range []string{"../a", "skills/sample/../a", "skills/sample/extra/SKILL.md", "skills/orphan/a", "skills/SAMPLE/skill.md"} {
			invalid(fixture.Manifest, append(files, ResourceFile{name, "100644", nil}))
		}
		files[0].Mode = "120000"
		invalid(fixture.Manifest, files)
	}
}

func TestResourceBindings(t *testing.T) {
	fixture := resourcetest.Build(resourcetest.Multi)
	for _, file := range []string{"agents.json", "squads.json", "workflows/sample.json"} {
		p := ResourcePackage{Files: map[string][]byte{}, Skills: map[string]string{"sample": "x"}, Workflows: map[string]ResourceWorkflow{}}
		for path, b := range fixture.Files {
			p.Files[path] = b
		}
		switch file {
		case "agents.json":
			p.Files[file] = []byte(`[{"name":"Reader","key":"reader"},{"name":"Reader","key":"other"}]`)
		case "squads.json":
			p.Files[file] = []byte(`[{"name":"Squad","key":"s","leader_key":"missing"}]`)
		default:
			p.Files[file] = []byte(`{"workflow":"sample","version":"1","reviewer":"Missing"}`)
		}
		if p.resolveBindings() == nil {
			t.Errorf("accepted %s", file)
		}
	}
}

func TestResourceSteps(t *testing.T) {
	for _, v := range []resourcetest.Variant{resourcetest.Analysis, resourcetest.AddedStep, resourcetest.Alternate, resourcetest.Plain, resourcetest.MissingMember, resourcetest.DuplicateName, resourcetest.UnknownStatus, resourcetest.UnsafePath, resourcetest.AnalysisBadDigest} {
		f := resourcetest.Build(v)
		var files []ResourceFile
		for path, b := range f.Files {
			files = append(files, ResourceFile{path, "100644", b})
		}
		p, err := ParseResourcePackage(f.Manifest, files)
		switch v {
		case resourcetest.Analysis, resourcetest.AddedStep, resourcetest.Alternate:
			if err != nil || p.Workflows["analysis-demo"].Roles["复核员"] != "review" {
				t.Errorf("variant %d: unresolved role, %v", v, err)
			}
		case resourcetest.Plain:
			if err != nil || len(p.Workflows) != 0 {
				t.Errorf("plain: %v", err)
			}
		default:
			if err == nil {
				t.Errorf("accepted invalid variant %d", v)
			}
		}
	}
}

func TestResourceAgentLimits(t *testing.T) {
	for _, value := range []any{nil, false, "3", 1.2, 0, -1, 51, 1 << 40, []int{2}, map[string]int{"a": 1}, 1, 50} {
		release := resourcetest.WithLimits(map[string]any{"analyst": value, "review": 3})
		var files []ResourceFile
		for path, raw := range release.Files {
			files = append(files, ResourceFile{path, "100644", raw})
		}
		p, err := ParseResourcePackage(release.Manifest, files)
		if err != nil {
			t.Fatal(err)
		}
		want := int32(0)
		if n, ok := value.(int); ok && (n == 1 || n == 50) {
			want = int32(n)
		}
		if p.Agents[0].MaxConcurrentTasks != want || p.Agents[1].MaxConcurrentTasks != 3 || p.Agents[2].MaxConcurrentTasks != 0 || (len(p.Warnings) > 0) != (want == 0) {
			t.Fatalf("value %v: %+v %v", value, p.Agents, p.Warnings)
		}
	}
}
