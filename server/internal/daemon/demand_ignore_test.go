package daemon

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedIgnore(t *testing.T) {
	for _, mode := range []string{"worktree", "in_place"} {
		for _, prefix := range []string{"", "specs/\r\n.specify/\r\n", "/.specify/\n/.multica/\n"} {
			root := directRepo(t)
			w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: "FD-123"}, RunID: fixtureRun}
			git := func(args ...string) string {
				v, e := w.git(t.Context(), args...)
				if e != nil {
					t.Fatal(args, e)
				}
				return v
			}
			fakeDirectMember(t, root, ".gitignore", prefix)
			git("add", ".gitignore")
			git("commit", "-m", "ignore")
			git("branch", w.Branch)
			fakeDirectMember(t, root, constitutionPath, "policy")
			fakeDirectMember(t, root, ".specify/config", "private")
			c := &protocol.DemandContext{Interaction: true, ExecutionMode: mode, WorkspaceKey: fixtureRun, Branch: w.Branch, RunID: fixtureRun}
			fakeDirectMember(t, root, "button", "unrelated local edit")
			state := t.TempDir()
			if e := w.openManaged(t.Context(), state, c); e != nil {
				t.Fatal(e)
			}
			if e := w.ensureConfig(t.Context(), c); e != nil {
				t.Fatal(e)
			}
			if e := w.ensureConfig(t.Context(), c); e != nil {
				t.Fatal(e)
			}
			for _, path := range []string{"specs/test", ".multica/file", ".specify/feature.json", ".specify/memory/a", ".specify/memory/deep/constitution.md", constitutionPath} {
				_, e := w.git(t.Context(), "check-ignore", "--no-index", "-q", "--", path)
				if (e != nil) != (path == constitutionPath) {
					t.Fatal(path, e)
				}
			}
			if err := os.MkdirAll(filepath.Join(w.Tree, "specs"), 0700); err != nil {
				t.Fatal(err)
			}
			ev := map[string]any{}
			if e := w.directCandidate(t.Context(), ev); e != nil {
				t.Fatal(e)
			}
			if git("diff", "--cached", "--name-only") != "" {
				t.Fatal("index modified")
			}
			if got := git("show", ev["tree"].(string)+":button"); got != "original" {
				t.Fatal("user edit in delivery", got)
			}
			if body, e := os.ReadFile(filepath.Join(root, "button")); e != nil || string(body) != "unrelated local edit" {
				t.Fatal("user edit lost", e)
			}
			if mode == "in_place" {
				fakeDirectMember(t, root, "button", "user edit plus member edit")
				if err := w.directCandidate(t.Context(), map[string]any{}); err == nil || err.Error() != "local_edit_conflict" {
					t.Fatal("overlapping edit silently excluded", err)
				}
				fakeDirectMember(t, root, "button", "unrelated local edit")
			}
			files := git("ls-tree", "-r", "--name-only", ev["tree"].(string))
			if strings.Contains(files, constitutionPath) != (mode == "in_place") || strings.Contains(files, ".specify/config") {
				t.Fatal(files)
			}
			sha := git("commit-tree", ev["tree"].(string), "-p", w.BaseSHA, "-m", "verified")
			git("branch", "verified", sha)
			clone := t.TempDir()
			git("clone", "-b", "verified", root, clone)
			if _, e := os.Stat(filepath.Join(clone, constitutionPath)); (e == nil) != (mode == "in_place") {
				t.Fatal(e)
			}
			git("update-ref", "refs/heads/"+w.Branch, sha, w.BaseSHA)
			git("read-tree", sha)
			if e := w.verifyConfig(t.Context()); e != nil {
				t.Fatal("lost receipt cannot be verified", e)
			}
			fakeDirectMember(t, w.Tree, ".gitignore", "changed")
			if w.verifyConfig(t.Context()) == nil {
				t.Fatal("user edit")
			}
		}
	}
}

func TestManagedIgnoreRecovery(t *testing.T) {
	for _, scenario := range []string{"local-exclude", "pending", "written", "user-edit", "completed"} {
		t.Run(scenario, func(t *testing.T) {
			root := directRepo(t)
			w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: "FD-123"}, RunID: fixtureRun}
			if _, err := w.git(t.Context(), "branch", w.Branch); err != nil {
				t.Fatal(err)
			}
			c := &protocol.DemandContext{Interaction: true, ExecutionMode: "in_place", WorkspaceKey: fixtureRun, Branch: w.Branch, RunID: fixtureRun}
			if err := w.openManaged(t.Context(), t.TempDir(), c); err != nil {
				t.Fatal(err)
			}
			exclude := filepath.Join(root, ".git", "info", "exclude")
			if scenario == "local-exclude" {
				if err := os.WriteFile(exclude, []byte("/specs/\n/.multica/\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.ensureConfig(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(root, ".gitignore")
			if scenario == "local-exclude" {
				if err := os.WriteFile(exclude, nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := w.verifyConfig(t.Context()); err != nil {
					t.Fatal("rules not portable", err)
				}
				return
			}
			path := filepath.Join(w.bindingDir, "config.json")
			if scenario != "completed" {
				pending := *w.Config
				pending.Pending = true
				raw, err := json.Marshal(pending)
				if err != nil {
					t.Fatal(err)
				}
				if err := atomicDemandFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if scenario != "written" {
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "user-edit" {
				fakeDirectMember(t, root, ".gitignore", "user")
			}
			w.Config = nil
			err := w.ensureConfig(t.Context(), c)
			if scenario == "pending" || scenario == "written" {
				if err != nil {
					t.Fatal(err)
				}
				var saved platformManifest
				if demandRead(path, &saved) != nil || saved.Pending {
					t.Fatal("configuration was not sealed")
				}
				if err = w.verifyConfig(t.Context()); err != nil {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("overwrote user change")
			}
		})
	}
}
