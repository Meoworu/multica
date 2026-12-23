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

func TestPlanningPolicyRecovery(t *testing.T) {
	for _, mode := range []string{"in_place", "worktree"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			root := directRepo(t)
			state := t.TempDir()
			c := &protocol.DemandContext{RoleKey: "product", Interaction: true, ExecutionMode: mode, WorkspaceKey: fixtureRun, Branch: "FD-123", RunID: fixtureRun}
			if _, err := demandGit(ctx, root, nil, "branch", c.Branch); err != nil {
				t.Fatal(err)
			}
			open := func() *demandWorkspace {
				w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: c.Branch}, RunID: fixtureRun}
				if err := w.openManaged(ctx, state, c); err != nil {
					t.Fatal(err)
				}
				if err := w.ensureConfig(ctx, c); err != nil {
					t.Fatal(err)
				}
				return w
			}
			w := open()
			if err := os.MkdirAll(filepath.Join(w.Tree, "specs"), 0700); err != nil {
				t.Fatal(err)
			}
			snapshot := func(w *demandWorkspace) string {
				ev := map[string]any{}
				if err := w.memberCandidate(ctx, c, ev); err != nil {
					t.Fatal(c.RoleKey, err)
				}
				return ev["tree"].(string)
			}
			c.BaseSHA = w.BaseSHA
			c.ConfigDigest = w.Config.digest()
			c.PreviousTree = snapshot(w)
			c.RoleKey = "planning"
			w = open()
			fakeDirectMember(t, w.Tree, constitutionPath, "new policy")
			fakeDirectMember(t, w.Tree, ".specify/feature.json", "private")
			tree := snapshot(w)
			if tree == c.PreviousTree || !w.planningAddition(ctx, c, tree) {
				t.Fatal("unexpected planning delta")
			}
			w = open()
			if _, err := w.checkPreviousCandidate(ctx, c); err != nil {
				t.Fatal("resume", err)
			}
			if snapshot(w) != tree || w.Config.digest() != c.ConfigDigest || !w.Config.Files[1].Selected {
				t.Fatal("retry lost the policy or changed the run digest")
			}
			fakeDirectMember(t, w.Tree, constitutionPath, "regenerated policy")
			regenerated := snapshot(w)
			if regenerated == tree || w.Config.digest() != c.ConfigDigest {
				t.Fatal("retry did not refresh only the working policy")
			}
			c.PreviousTree = regenerated
			w = open()
			fakeDirectMember(t, w.Tree, constitutionPath, "changed after handoff")
			if err := w.memberCandidate(ctx, c, map[string]any{}); err == nil {
				t.Fatal("accepted change to an already handed-off policy")
			}
			fakeDirectMember(t, w.Tree, constitutionPath, "regenerated policy")
			tree = regenerated
			c.RoleKey = "developer"
			w = open()
			if snapshot(w) != tree || w.Config.digest() != c.ConfigDigest {
				t.Fatal("handoff changed candidate")
			}
			if staged, err := w.git(ctx, "diff", "--cached", "--name-only"); err != nil || staged != "" {
				t.Fatal("real index modified")
			}
			w.FeatureRel = "specs/FD-123"
			fakeDirectMember(t, w.Tree, "button", "interrupted")
			c.RecoverWrites = true
			if _, err := w.checkPreviousCandidate(ctx, c); err == nil {
				t.Fatal("resumed unrecorded edit")
			}
			record, _ := json.Marshal(map[string]any{"version": 1, "runId": fixtureRun, "checkout": map[string]string{"head": c.BaseSHA, "branch": c.Branch}, "targets": map[string]any{"button": map[string]any{"latest": demandDigest([]byte("interrupted")), "mode": 0}}})
			fakeDirectMember(t, w.Tree, filepath.Join(w.FeatureRel, "runs", fixtureRun, "flash-baseline.json"), string(record))
			if _, err := w.checkPreviousCandidate(ctx, c); err != nil {
				t.Fatal("retry with recorded edits", err)
			}
			c.RecoverWrites = false
			if _, err := w.checkPreviousCandidate(ctx, c); err == nil {
				t.Fatal("ordinary dispatch accepted interrupted edits")
			}
			fakeDirectMember(t, w.Tree, constitutionPath, "overwritten")
			if err := w.verifyConfig(ctx); err == nil {
				t.Fatal("accepted overwrite")
			}
		})
	}
}
