package execenv

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSubscriptionPrepareAndReuse(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) {
			t.Setenv("CODEX_HOME", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			f := newSubscriptionFixture(t)
			script, err := os.ReadFile(filepath.Join(f.versions[0].root, "scripts", "read.py"))
			if err != nil {
				t.Fatal(err)
			}
			pinned := SkillContextForEnv{ID: "s1", Name: "sample", SnapshotID: "a", Content: "---\nname: sample\n---\nraw\r\n", Files: []SkillFileContextForEnv{
				{Path: "scripts/lib/read.py", Content: string(script)},
				{Path: "templates/input.bin", Bytes: []byte{0xff, 0}},
			}}
			task := TaskContextForEnv{IssueID: "issue", AgentSkills: []SkillContextForEnv{pinned, {ID: "ordinary", Name: "sample", Content: "other"}}}
			params := PrepareParams{WorkspacesRoot: filepath.Join(t.TempDir(), "Task Root"), WorkspaceID: "ws", TaskID: "11111111-1111-1111-1111-111111111111", Provider: provider, Task: task, AgentName: "agent"}
			env, err := Prepare(params, testLogger())
			if err != nil {
				t.Fatal(err)
			}
			defer env.Cleanup(true)
			verify := func(env *Environment) {
				t.Helper()
				root := env.SkillDirectories["s1"]
				if !filepath.IsAbs(root) || isPathUnder(env.WorkDir, root) || !strings.Contains(root, "Task Root") || root == env.SkillDirectories["ordinary"] || env.SkillDirectories["ordinary"] == "" {
					t.Fatalf("bad skill mapping: %v", env.SkillDirectories)
				}
				if len(env.PreparedSkillNames) != 2 || env.PreparedSkillNames[1] != "sample" {
					t.Fatalf("native skill mapping shifted: %v", env.PreparedSkillNames)
				}
				for path, want := range map[string][]byte{"SKILL.md": []byte(pinned.Content), "scripts/lib/read.py": script, "templates/input.bin": {255, 0}} {
					full := filepath.Join(root, path)
					got, err := os.ReadFile(full)
					if err != nil || !bytes.Equal(got, want) {
						t.Fatalf("file %q: %v %v", path, got, err)
					}
					info, err := os.Stat(full)
					if err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o333 != 0 {
						t.Fatalf("unexpected permissions for %s", path)
					}
				}
				if err := filepath.Walk(env.WorkDir, func(path string, info os.FileInfo, err error) error {
					if err != nil {
						return err
					}
					if info.Name() == "read.py" || info.Mode()&os.ModeSymlink != 0 {
						t.Errorf("subscription in project: %s", path)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			verify(env)
			old := env.SkillDirectories["s1"]
			env.CleanupSubscriptions()
			next := Reuse(ReuseParams{WorkDir: env.WorkDir, Provider: provider, Task: task}, testLogger())
			if next == nil {
				t.Fatal("reuse failed")
			}
			defer next.CleanupSubscriptions()
			verify(next)
			if _, err := os.Stat(old); !os.IsNotExist(err) {
				t.Fatal("old resources still present")
			}
		})
	}
}

func TestSubscriptionInvalidTask(t *testing.T) {
	for _, p := range []string{"../out", "SKILL.md", "/absolute", "scripts/../../file", "a//b"} {
		env := &Environment{RootDir: t.TempDir(), WorkDir: t.TempDir(), SkillDirectories: map[string]string{}}
		s := SkillContextForEnv{ID: "id", Name: "sample", SnapshotID: "pin", Content: "body", Files: []SkillFileContextForEnv{{Path: p}}}
		if err := env.installSubscriptions("claude", []SkillContextForEnv{s}); err == nil || len(env.SkillDirectories) != 0 {
			t.Fatalf("invalid path accepted: %s", p)
		}
	}
}
