package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

const fixtureRun = "1c535de3-4973-4391-b99e-6f27bfe4a329"
const fixtureIssue = "01a27e3c-175e-7d38-a3c9-dbb71515c798"

func directFiles(t *testing.T, root, branch string) {
	prefix := "specs/FD-7/"
	run := prefix + "runs/" + fixtureRun + "/"
	put := func(path string, data any) { b, _ := json.Marshal(data); fakeDirectMember(t, root, path, string(b)) }
	put(run+"state.json", map[string]string{"issue": fixtureIssue, "project": root, "runId": fixtureRun, "pmo": "FD-7", "branch": branch})
	file := prefix + "materials/screen.png"
	fakeDirectMember(t, root, file, "fixture screenshot")
	manifest := prefix + "materials/manifest.json"
	put(manifest, map[string]any{"pmo": "FD-7", "ui": map[string]string{"status": "not-applicable"}, "materials": []map[string]string{{"origin": "local", "path": file, "role": "primary", "status": "ready", "sha256": demandDigest([]byte("fixture screenshot"))}}})
	sum, _ := demandFileHash(filepath.Join(root, manifest))
	put(run+"materials.json", map[string]any{"ui": map[string]string{"status": "not-applicable"}, "usable": true, "pmo": "FD-7", "runId": fixtureRun, "manifestDigest": sum, "sourceManifestPath": manifest})
}

func TestDirectHandoff(t *testing.T) {
	for _, branch := range []string{"FD-7", "feature/ui"} {
		t.Run(branch, func(t *testing.T) {
			root := directRepo(t)
			bin := t.TempDir()
			if e := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0700); e != nil {
				t.Fatal(e)
			}
			t.Setenv("MULTICA_WORKBENCH_CONTROL", "1")
			t.Setenv("MULTICA_WORKBENCH_BIN", bin)
			ref, _ := json.Marshal(localDirectoryRef{LocalPath: root, DaemonID: "mac", ExecutionMode: "in_place"})
			c := &protocol.DemandContext{FeishuOwner: fixtureIssue, Direct: true, Version: protocol.DemandVersion, Phase: "materials", RoleKey: "materials", Command: protocol.DemandExecute, Branch: branch, PMO: "FD-7", Epoch: 1, Revision: 1, TaskID: "task", WorkspaceID: "ws", ProjectID: "project", IssueID: fixtureIssue, DaemonID: "mac", ResourceID: "resource"}
			task := Task{DispatchedAt: "generation", ID: "task", WorkspaceID: "ws", ProjectID: "project", IssueID: fixtureIssue, RuntimeID: "rt", Agent: &AgentData{Name: "fixture"}, Demand: c, ProjectResources: []ProjectResourceData{{ID: "resource", ResourceType: "local_directory", ResourceRef: ref}}}
			var ran int
			for _, role := range []string{"denied", "materials", "product", "planning", "developer", "developer"} {
				c.RoleKey = role
				c.Phase = role
				reports := make(chan protocol.DemandReport, 4)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/demand") {
						var x protocol.DemandReport
						_ = json.NewDecoder(r.Body).Decode(&x)
						reports <- x
					}
					_, _ = io.WriteString(w, "{}")
				}))
				defer srv.Close()
				client, server := net.Pipe()
				defer client.Close()
				defer server.Close()
				go func(allowed bool) {
					in, out := json.NewDecoder(server), json.NewEncoder(server)
					for {
						var g workbenchGrant
						if in.Decode(&g) != nil || out.Encode(allowed) != nil {
							return
						}
					}
				}(role != "denied")
				d := &Daemon{localPathLocks: NewLocalPathLocker(), client: NewClient(srv.URL), logger: slog.Default(), workspaces: make(map[string]*workspaceState), runtimeIndex: map[string]Runtime{"rt": {ID: "rt", Provider: "codex"}}, activeEnvRoots: make(map[string]int), cancelPollInterval: time.Hour, cfg: Config{WorkspacesRoot: t.TempDir(), LocalStateDir: t.TempDir(), LocalControl: true, LocalWorkspace: "ws", DaemonID: "mac", LocalGrants: client}}
				d.client.SetToken("fixture")
				d.runner = taskRunnerFunc(func(ctx context.Context, task Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
					ran++
					got, _ := demandGit(ctx, root, nil, "branch", "--show-current")
					env := task.directEnv
					if got != branch || env["QSPEC_MULTICA_BRANCH"] != branch || env["QSPEC_MULTICA_FEATURE"] != filepath.Join(root, "specs/FD-7") {
						t.Fatal(got, env)
					}
					if role == "materials" {
						if env["QSPEC_QUESTION_FILE"] == "" {
							t.Fatal("missing material question path")
						}
						if env["QSPEC_MULTICA_RUN"] != "new" {
							t.Fatal(env)
						}
						directFiles(t, root, branch)
					} else if env["QSPEC_MULTICA_RUN"] != fixtureRun {
						t.Fatal(env)
					}
					if role == "product" {
						for _, p := range []string{"spec.md", "checklists/requirements.md"} {
							fakeDirectMember(t, root, "specs/FD-7/"+p, "WORK-7")
						}
					}
					if role == "planning" {
						for _, p := range []string{"spec.md", "checklists/requirements.md", "materials/screen.png"} {
							if _, e := os.ReadFile(filepath.Join(root, "specs/FD-7", p)); e != nil {
								t.Fatal(e)
							}
						}
					}
					if role == "developer" && !c.RecoverWrites {
						fakeDirectMember(t, root, "button", "interrupted")
						record, _ := json.Marshal(map[string]any{"version": 1, "runId": fixtureRun, "checkout": map[string]string{"head": c.BaseSHA, "branch": branch}, "targets": map[string]any{"button": map[string]any{"initial": demandDigest([]byte("original\n")), "latest": demandDigest([]byte("interrupted")), "mode": 0}}})
						fakeDirectMember(t, root, "specs/FD-7/runs/"+fixtureRun+"/flash-baseline.json", string(record))
						return TaskResult{Status: "failed"}, nil
					}
					return TaskResult{Status: "completed"}, nil
				})
				d.handleTask(t.Context(), task, newTestTaskSlot(0))
				if role == "denied" {
					if len(reports) != 1 || (<-reports).Reason != "grant_expired" {
						t.Fatal("missing denial receipt")
					}
					if ran != 0 {
						t.Fatal("ran before authorization")
					}
					continue
				}
				if len(reports) != 2 {
					t.Fatalf("%s reports %d", role, len(reports))
				}
				<-reports
				x := <-reports
				if role == "developer" && !c.RecoverWrites {
					if x.Outcome != "failed" || c.PreviousTree == "" {
						t.Fatal(x)
					}
					c.RecoverWrites = true
					continue
				}
				var evidence protocol.DirectEvidence
				if err := json.Unmarshal(x.Evidence, &evidence); err != nil {
					t.Fatal(err)
				}
				if role == "developer" && (evidence.Diff == "" || evidence.Tree == c.PreviousTree) {
					t.Fatal(evidence)
				}
				c.PreviousTree = evidence.Tree
				if x.Outcome != "completed" || x.RunID != fixtureRun {
					t.Fatalf("%s: %+v", role, x)
				}
				c.BaseSHA = x.BaseSHA
				c.RunID = x.RunID
			}
			if ran != 5 {
				t.Fatal(ran)
			}
		})
	}
}

func TestDirectCommit(t *testing.T) {
	for _, kind := range []string{"approved", "empty", "interrupted", "partial", "disappeared", "staged", "drift", "conflict"} {
		t.Run(kind, func(t *testing.T) {
			root := directRepo(t)
			ctx := t.Context()
			head, e := prepareDirect(ctx, root, "FD-7", "")
			if e != nil {
				t.Fatal(e)
			}
			w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: "FD-7", PMO: "FD-7", Issue: fixtureIssue}, BaseSHA: head}
			if e = w.checkSpecs(ctx, true); e != nil {
				t.Fatal(e)
			}
			directFiles(t, root, "FD-7")
			c := &protocol.DemandContext{PMO: w.PMO, Branch: w.Branch, RunID: fixtureRun, BaseSHA: head, DemandID: "test"}
			if kind == "conflict" {
				w.Issue = "01a27e3c-175e-7d38-a3c9-dbb71515c799"
				c.RoleKey = "materials"
				c.RunID = ""
				ev := map[string]any{}
				if _, e = w.directEnv(ctx, c, ev); e == nil || ev["old_run"] != fixtureRun {
					t.Fatal(e, ev)
				}
				c.OldRun = fixtureRun
				c.OldIssue = fixtureIssue
				c.Choice = "reuse"
				for range 2 {
					env, e := w.directEnv(ctx, c, ev)
					if e != nil || env["QSPEC_MULTICA_REUSE"] != fixtureRun {
						t.Fatal(env, e)
					}
				}
				newRun := "1c535de3-4973-4391-b99e-6f27bfe4a330"
				record, _ := json.Marshal(map[string]string{"issue": w.Issue, "project": root, "branch": w.Branch, "runId": newRun, "pmo": w.PMO, "reuse": fixtureRun})
				fakeDirectMember(t, root, "specs/FD-7/runs/"+newRun+"/state.json", string(record))
				c.Choice = "fresh"
				env, err := w.directEnv(ctx, c, ev)
				if err != nil || env["QSPEC_MULTICA_RUN"] != newRun || env["QSPEC_MULTICA_FRESH_FROM"] != fixtureRun || env["QSPEC_MULTICA_REUSE"] != "" {
					t.Fatal(env, err)
				}
				return
			}
			if kind != "empty" {
				fakeDirectMember(t, root, "button", "approved\n")
			}
			w.RunID = fixtureRun
			w.FeatureRel = "specs/FD-7"
			targets := map[string]any{}
			if kind != "empty" {
				targets["button"] = map[string]any{"initial": demandDigest([]byte("original\n")), "latest": demandDigest([]byte("approved\n")), "mode": 0}
			}
			if kind == "partial" {
				fakeDirectMember(t, root, "added", "new")
				targets["added"] = map[string]any{"initial": "missing", "latest": demandDigest([]byte("new")), "mode": 0}
			}
			b, _ := json.Marshal(map[string]any{"version": 1, "runId": fixtureRun, "checkout": map[string]string{"head": head, "branch": w.Branch}, "targets": targets})
			fakeDirectMember(t, root, w.FeatureRel+"/runs/"+fixtureRun+"/flash-baseline.json", string(b))
			ev := map[string]any{}
			if e = w.directCandidate(ctx, ev); e != nil {
				t.Fatal(e)
			}
			if _, e = w.commitDirect(ctx, c, ev); e == nil {
				t.Fatal("no approval")
			}
			c.Approval = &protocol.DemandApproval{ActorID: "member", Choice: "approve", Acceptance: "manual", Head: head, CandidateTree: ev["tree"].(string)}
			if _, e = w.commitDirect(ctx, c, ev); e == nil {
				t.Fatal("missing report digest")
			}
			fakeDirectMember(t, root, w.FeatureRel+"/spec.md", "reviewed")
			c.Approval.ReportDigest = demandDigest([]byte("report"))
			c.Approval.SpecDigest = demandDigest([]byte("reviewed"))
			fakeDirectMember(t, root, w.FeatureRel+"/acceptance-items.json", "baseline")
			c.Approval.BaselineDigest = demandDigest([]byte("baseline"))
			if kind == "approved" {
				c.Approval.VerifyOnly = true
				if _, e = w.commitDirect(ctx, c, ev); e == nil || e.Error() != "commit_failed" {
					t.Fatal(e)
				}
				fakeDirectMember(t, root, w.FeatureRel+"/spec.md", "changed")
				if _, e = w.commitDirect(ctx, c, ev); e != errCandidate {
					t.Fatal(e)
				}
				fakeDirectMember(t, root, w.FeatureRel+"/spec.md", "reviewed")
				c.Approval.VerifyOnly = false
			}
			if kind == "staged" {
				if _, e = w.git(ctx, "add", "-f", "specs"); e != nil {
					t.Fatal(e)
				}
			}
			if kind == "interrupted" {
				tree := c.Approval.CandidateTree
				sha, err := w.git(ctx, "commit-tree", tree, "-p", head, "-m", w.PMO+"\n\nMultica-Demand: "+c.DemandID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = w.git(ctx, "update-ref", "HEAD", sha, head); err != nil {
					t.Fatal(err)
				}
				for _, source := range []string{head, tree} {
					if source == tree {
						fakeDirectMember(t, root, "other", "user")
						if _, err = w.git(ctx, "add", "other"); err != nil {
							t.Fatal(err)
						}
					}
					before, _ := w.git(ctx, "write-tree")
					if _, err = w.commitDirect(ctx, c, map[string]any{}); err == nil || err.Error() != "index_update_failed" {
						t.Fatal(err)
					}
					if after, _ := w.git(ctx, "write-tree"); after != before {
						t.Fatal("index changed")
					}
				}
				if _, err = w.git(ctx, "read-tree", tree); err != nil {
					t.Fatal(err)
				}
				if _, err = w.commitDirect(ctx, c, ev); err != nil || ev["commit"] != sha {
					t.Fatal(err, ev)
				}
				return
			}
			if kind == "disappeared" || kind == "partial" {
				fakeDirectMember(t, root, "button", "original\n")
				if w.directCandidate(ctx, map[string]any{}) == nil {
					t.Fatal("lost target accepted")
				}
			}
			if kind == "drift" {
				fakeDirectMember(t, root, "other", "user")
				c.Approval.VerifyOnly = true
				if _, e = w.commitDirect(ctx, c, ev); e != errCandidate {
					t.Fatal(e)
				}
				c.Approval.VerifyOnly = false
			}
			for range 2 {
				ev = map[string]any{}
				_, e = w.commitDirect(ctx, c, ev)
				got, _ := w.git(ctx, "rev-parse", "HEAD")
				if kind == "approved" {
					if e != nil || ev["commit"] != got || got == head {
						t.Fatal(e, ev, got)
					}
					if status, _ := w.git(ctx, "status", "--porcelain"); status != "" {
						t.Fatal(status)
					}
					if parent, _ := w.git(ctx, "rev-parse", "HEAD^"); parent != head {
						t.Fatal("duplicate")
					}
				} else if (e == nil) != (kind == "empty") || got != head || ev["commit"] != nil {
					t.Fatal(e, ev, got)
				}
			}
			if remote, e := w.git(ctx, "ls-remote", "--heads", "origin", "FD-7"); e != nil || remote != "" {
				t.Fatal(remote, e)
			}
		})
	}
}

func TestUIReadOnlyCandidate(t *testing.T) {
	ctx := t.Context()
	root := directRepo(t)
	head, err := prepareDirect(ctx, root, "FD-7", "")
	if err != nil {
		t.Fatal(err)
	}
	w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: "FD-7", PMO: "FD-7", Issue: fixtureIssue}, BaseSHA: head, RunID: fixtureRun}
	if err = w.checkSpecs(ctx, true); err != nil {
		t.Fatal(err)
	}
	fakeDirectMember(t, root, "button", "approved\n")
	if _, err = w.git(ctx, "add", "button"); err != nil {
		t.Fatal(err)
	}
	tree, err := w.git(ctx, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.git(ctx, "restore", "--staged", "button"); err != nil {
		t.Fatal(err)
	}
	c := &protocol.DemandContext{RoleKey: "ui-test"}
	for _, invalid := range []string{"", "bad-tree"} {
		c.PreviousTree = invalid
		if w.memberCandidate(ctx, c, map[string]any{}) == nil {
			t.Fatal("invalid reviewed candidate accepted")
		}
	}
	c.PreviousTree = tree
	if err = w.memberCandidate(ctx, c, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if w.directCandidate(ctx, map[string]any{}) == nil {
		t.Fatal("delivery allowed without baseline")
	}
	c.RoleKey = "developer"
	if w.memberCandidate(ctx, c, map[string]any{}) == nil {
		t.Fatal("role bypass")
	}
	c.RoleKey = "ui-test"
	fakeDirectMember(t, root, "button", "changed\n")
	if w.memberCandidate(ctx, c, map[string]any{}) == nil {
		t.Fatal("candidate drift")
	}
}

func TestManualReviewEvidence(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := demandWorkspace{demandIdentity: demandIdentity{Tree: root}, FeatureRel: "specs/FD-7", RunID: fixtureRun}
	c := &protocol.DemandContext{TaskID: "current", RoleKey: "review", PreviousTree: "tree", BaseSHA: "head"}
	fakeDirectMember(t, root, w.FeatureRel+"/spec.md", "acceptance")
	fakeDirectMember(t, root, w.FeatureRel+"/acceptance-items.json", `{"items":[{"id":"AC-1","text":"acceptance"}]}`)
	ev := map[string]any{}
	for _, task := range []string{"old", "current"} {
		fakeDirectMember(t, root, w.FeatureRel+"/runs/"+fixtureRun+"/review-gate-report.md", "Review Task: "+task+"\nReviewed HEAD: head\nReviewed Candidate Tree: tree\nGATE: PASS\n")
		err := w.manualEvidence(c, ev)
		if (task == "current") != (err == nil) {
			t.Fatal(task, err)
		}
	}
	r := ev["review"].(protocol.ReviewReceipt)
	if !r.Criteria["AC-1"] {
		t.Fatal("missing default required criterion")
	}
	c.RoleKey = "manual-test"
	c.ReviewedSpec = r.SpecDigest
	c.ReviewedBaseline = r.BaselineDigest
	fakeDirectMember(t, root, w.FeatureRel+"/spec.md", "acceptance updated")
	if err := w.manualEvidence(c, ev); err != errCandidate {
		t.Fatal(err)
	}
	fakeDirectMember(t, root, w.FeatureRel+"/spec.md", "acceptance")
	fakeDirectMember(t, root, w.FeatureRel+"/acceptance-items.json", "{}")
	if err := w.manualEvidence(c, ev); err != errCandidate {
		t.Fatal(err)
	}
}

func TestManagedAcceptanceIdentity(t *testing.T) {
	for _, mode := range []string{"worktree", "in_place"} {
		for _, entry := range []string{"single", "delegated"} {
			c := &protocol.DemandContext{Interaction: true, ExecutionMode: mode, BaseSHA: "head", PreviousTree: "tree", TaskID: entry, RoleKey: "manual-test", Phase: "manual-test"}
			task := Task{ID: entry, Demand: c, directEnv: map[string]string{"REVIEWED_HEAD": "head", "REVIEWED_CANDIDATE_TREE": "tree", "QSPEC_AGENT_TASK": entry, "QSPEC_ACCEPTANCE_TASK": entry, "QSPEC_AGENT_ROLE": c.RoleKey}}
			if !validAcceptanceTask(task) {
				t.Fatal(mode, entry)
			}
			for key := range task.directEnv {
				old := task.directEnv[key]
				task.directEnv[key] = ""
				if validAcceptanceTask(task) {
					t.Fatal("missing", key)
				}
				task.directEnv[key] = old
			}
		}
	}
}
