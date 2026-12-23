package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func developmentRepo(t *testing.T) (string, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(filepath.Dir(root), filepath.Base(root)+"-remote.git")
	for _, args := range [][]string{{"init", "-b", "master"}, {"-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "base"}, {"clone", "--bare", root, remote}, {"remote", "add", "origin", remote}} {
		if _, err := demandGit(t.Context(), root, nil, args...); err != nil {
			t.Fatal(args, err)
		}
	}
	return root, remote
}

func TestDevelopmentTarget(t *testing.T) {
	for _, mode := range []string{"in_place", "worktree"} {
		for _, kind := range []string{"local", "remote", "new", "default", "reuse"} {
			t.Run(mode+"/"+kind, func(t *testing.T) {
				root, remote := developmentRepo(t)
				tree := root
				if mode == "worktree" {
					tree = filepath.Join(filepath.Dir(root), "tree")
				}
				branch := "FD-447631-mul"
				if kind == "default" {
					branch = "FD-447631"
				}
				if kind == "reuse" {
					branch = "feature/booking"
					if mode == "in_place" {
						if _, e := demandGit(t.Context(), root, nil, "switch", "-c", branch); e != nil {
							t.Fatal(e)
						}
					}
				}
				if kind == "local" || kind == "remote" {
					dir := root
					if kind == "remote" {
						dir = remote
					}
					if _, e := demandGit(t.Context(), dir, nil, "branch", branch); e != nil {
						t.Fatal(e)
					}
				}
				if e := os.WriteFile(filepath.Join(root, "user.txt"), []byte("keep"), 0600); e != nil {
					t.Fatal(e)
				}
				head, e := prepareTarget(t.Context(), root, tree, branch, "", func(string) error { return nil })
				if e != nil {
					t.Fatal(e)
				}
				if _, e = prepareDirect(t.Context(), tree, branch, head); e != nil {
					t.Fatal(e)
				}
				if kind == "remote" {
					if ref, _ := demandGit(t.Context(), tree, nil, "rev-parse", "--abbrev-ref", "@{upstream}"); ref != "origin/"+branch {
						t.Fatal(ref)
					}
				}
				if mode == "worktree" {
					if b, _ := demandGit(t.Context(), root, nil, "branch", "--show-current"); b != "master" {
						t.Fatal(b)
					}
				}
				if data, _ := os.ReadFile(filepath.Join(root, "user.txt")); string(data) != "keep" {
					t.Fatal("user file changed")
				}
			})
		}
	}
}

func TestDevelopmentDeviceRecovery(t *testing.T) {
	for _, mode := range []string{"worktree", "in_place"} {
		t.Run(mode, func(t *testing.T) {
			root, _ := developmentRepo(t)
			d := Daemon{cfg: Config{LocalStateDir: t.TempDir(), LocalControl: true, DaemonID: "fixture"}, localPathLocks: NewLocalPathLocker()}
			ref, _ := json.Marshal(map[string]string{"local_path": root, "daemon_id": "fixture", "execution_mode": mode})
			cmd := protocol.DevelopmentPreparation{ID: fixtureIssue, Resource: ref, Context: protocol.DemandContext{PMO: "FD-7", Branch: "feature/a", DaemonID: "fixture", IssueID: fixtureIssue, ResourceID: "resource", RunID: fixtureRun, WorkspaceKey: fixtureRun, DemandID: fixtureIssue, ExecutionMode: mode}}
			var result, duplicate protocol.PreparationResult
			if e := d.prepareDevelopment(t.Context(), &cmd, &result); e != nil {
				t.Fatal(e)
			}
			if e := d.prepareDevelopment(t.Context(), &cmd, &duplicate); e != nil || result != duplicate {
				t.Fatal("lost receipt", duplicate, e)
			}
			if mode == "worktree" && root == result.Directory {
				t.Fatal("changed source")
			}
			c := cmd.Context
			c.PreparedAgent, c.Direct, c.Interaction = true, true, true
			c.Command, c.Version, c.TaskID, c.Epoch, c.Revision, c.PreparedHead = protocol.DemandExecute, protocol.DemandVersion, "task", 1, 1, result.Head
			task := Task{ID: c.TaskID, IssueID: c.IssueID, Demand: &c, ProjectResources: []ProjectResourceData{{ID: c.ResourceID, ResourceType: localDirectoryResourceType, ResourceRef: ref}}}
			launches := 0
			d.runner = taskRunnerFunc(func(_ context.Context, got Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
				launches++
				if got.directEnv["QSPEC_MULTICA_WORKSPACE"] != result.Directory || got.directEnv["QSPEC_MULTICA_BRANCH"] != result.Branch {
					t.Fatal("incorrect checkout")
				}
				return TaskResult{}, nil
			})
			if _, err := d.runDirect(t.Context(), task, "fixture", 0, slog.Default()); err != nil {
				t.Fatal(err)
			}
			c.PreparedHead = strings.Repeat("a", 40)
			if _, err := d.runDirect(t.Context(), task, "fixture", 0, slog.Default()); err == nil || launches != 1 {
				t.Fatal("drifted checkout was launched")
			}
			cmd.Context.PreviousWorkspace = fixtureRun
			cmd.Context.RunID = "2108ccc2-28be-49d2-92a4-a2c90278f4f4"
			cmd.Context.WorkspaceKey = cmd.Context.RunID
			var fresh protocol.PreparationResult
			if e := d.prepareDevelopment(t.Context(), &cmd, &fresh); e != nil || fresh.Directory != result.Directory {
				t.Fatal(fresh, e)
			}
		})
	}
}
