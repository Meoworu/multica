package daemon

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func directRepo(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	git := func(args ...string) {
		t.Helper()
		if _, e := demandGit(t.Context(), root, nil, args...); e != nil {
			t.Fatal(args, e)
		}
	}
	git("init", "--bare", "-b", "master", "remote.git")
	git("init", "-b", "master", "app")
	git("-C", "app", "config", "user.name", "Fixture")
	git("-C", "app", "config", "user.email", "fixture@example.invalid")
	git("-C", "app", "remote", "add", "origin", filepath.Join(root, "remote.git"))
	if err = os.WriteFile(filepath.Join(root, "app", "button"), []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("-C", "app", "add", "button")
	git("-C", "app", "commit", "-qm", "fixture")
	git("-C", "app", "push", "origin", "master", "master:refs/heads/remote-only")
	return filepath.Join(root, "app")
}
func fakeDirectMember(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if !filepath.IsLocal(rel) {
		t.Fatal(rel)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestDirectFixture(t *testing.T) {
	root := directRepo(t)
	fakeDirectMember(t, root, "specs/FD-7/spec.md", "fixture")
	if out, e := demandGit(t.Context(), root, nil, "branch", "--show-current"); e != nil || out != "master" {
		t.Fatal(out, e)
	}
}
func TestDirectBranch(t *testing.T) {
	for _, name := range []string{"FD-7", "feature/ui"} {
		for _, kind := range []string{"current", "local", "remote", "new"} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				r := directRepo(t)
				git := func(args ...string) string {
					v, e := demandGit(t.Context(), r, nil, args...)
					if e != nil {
						t.Fatal(args, e)
					}
					return v
				}
				switch kind {
				case "current":
					git("switch", "-c", name)
				case "local":
					git("branch", name)
				case "remote":
					git("push", "origin", "HEAD:refs/heads/"+name)
				}
				h, e := prepareDirect(t.Context(), r, name, "")
				if e != nil || git("branch", "--show-current") != name || h != git("rev-parse", "HEAD") {
					t.Fatal(h, e)
				}
				if kind == "remote" && git("rev-parse", "--abbrev-ref", "@{upstream}") != "origin/"+name {
					t.Fatal("tracking")
				}
				if _, e = prepareDirect(t.Context(), r, "other", h); e == nil {
					t.Fatal("drift")
				}
			})
		}
	}
	r := directRepo(t)
	for _, n := range []string{"master", "main", "HEAD", "-b", "bad..ref"} {
		if _, e := prepareDirect(t.Context(), r, n, ""); e == nil {
			t.Fatal(n)
		}
	}
	fakeDirectMember(t, r, "button", "mine")
	if _, e := prepareDirect(t.Context(), r, "feature", ""); e == nil {
		t.Fatal("dirty")
	}
}

func TestConfirmationFiles(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "result.json")
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{"", false}, {`{"version":1,"kind":"ask","kind":"complete"}`, false},
		{`{"version":1,"kind":"ask"}`, true}, {`{"version":1,"kind":"complete","next":"developer"}`, false},
	} {
		fakeDirectMember(t, dir, "result.json", tc.body)
		_, err := readConfirmation(path, "product", "question", nil)
		if (err == nil) != tc.valid {
			t.Fatalf("body %q: %v", tc.body, err)
		}
	}
}

func TestConfirmationReceiptRetry(t *testing.T) {
	var attempts atomic.Int32
	bodies := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if n := attempts.Add(1); n <= 2 {
			bodies <- string(body)
			if n == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	d := Daemon{client: NewClient(srv.URL)}
	d.client.SetToken("fixture")
	task := Task{ID: "task", Demand: &protocol.DemandContext{ConfirmVersion: 1, RunID: "run", Phase: "product", Epoch: 2, Revision: 7}}
	if e := d.demandReport(t.Context(), task, nil, "failed", "member_failed", map[string]string{}); e != nil {
		t.Fatal(e)
	}
	if attempts.Load() != 2 || <-bodies != <-bodies {
		t.Fatal("terminal retry must replay the same report once")
	}
}

func TestConfirmationChangedBasis(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	w := demandWorkspace{demandIdentity: demandIdentity{Tree: root}}
	for _, name := range []string{"spec.md", "plan.md", "tasks.md"} {
		fakeDirectMember(t, root, name, "initial")
	}
	digest, e := w.analysisDigest()
	if e != nil {
		t.Fatal(e)
	}
	c := protocol.DemandContext{TaskID: "task", Confirmation: &protocol.Confirmation{Analysis: &protocol.Analysis{ArtifactDigest: digest}}, Decisions: map[string]string{"A": "fix"}}
	fakeDirectMember(t, root, "tasks.md", "changed")
	env := map[string]string{"QSPEC_QUESTION_FILE": filepath.Join(root, "question.txt"), "QSPEC_USER_ANSWER": "old"}
	if e = w.confirmationEnv(&c, env); e != nil || env["QSPEC_REANALYZE"] != "1" || env["QSPEC_USER_ANSWER"] != "" || env["QSPEC_DECISIONS"] != "" {
		t.Fatalf("prior authorization survived change: %v", e)
	}
}

func TestPlanningHandoffCriteria(t *testing.T) {
	root := directRepo(t)
	w := demandWorkspace{demandIdentity: demandIdentity{Tree: root}, MaterialDigest: "basis"}
	w.UI.State = "ready"
	w.UI.Modules = []materialModule{{ModuleID: "M"}}
	path := filepath.Join(root, "acceptance-items.json")
	if err := os.WriteFile(path, []byte(`{"manifestDigest":"basis","items":[{"id":"A","moduleIds":["M"]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(root, "result.json")
	if err := os.WriteFile(result, []byte(`{"version":1,"kind":"complete","next":"product"}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := readConfirmation(result, "planning", "", &w)
	if err != nil || w.checkHandoffCriteria(r) != nil {
		t.Fatal("clarification rejected", err)
	}
	r.Next = "developer"
	if w.checkHandoffCriteria(r) == nil || w.checkHandoffCriteria(nil) == nil {
		t.Fatal("missing targets accepted")
	}
	if err := os.WriteFile(path, []byte(`{"manifestDigest":"basis","items":[{"id":"A","moduleIds":["M"],"targets":["view.ts"]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := w.checkHandoffCriteria(r); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"QSPEC_QUESTION_FILE": filepath.Join(root, "question")}
	if err := w.confirmationEnv(&protocol.DemandContext{TaskID: "agent", Opinion: "context"}, env); err != nil || env["QSPEC_OPINION"] != "context" || env["QSPEC_USER_ANSWER"] != "" {
		t.Fatal(err)
	}
}

func TestDemandWorkspaceMatrix(t *testing.T) {
	for _, entry := range []string{"delegated", "single"} {
		for _, mode := range []string{"in_place", "worktree"} {
			for _, name := range []string{"FD-123", "feature/booking"} {
				for _, source := range []string{"local", "remote", "new"} {
					t.Run(entry+"/"+mode+"/"+name+"/"+source, func(t *testing.T) {
						root := directRepo(t)
						git := func(args ...string) string {
							v, e := demandGit(t.Context(), root, nil, args...)
							if e != nil {
								t.Fatal(args, e)
							}
							return v
						}
						if source != "new" {
							git("checkout", "-b", name)
							git("commit", "--allow-empty", "-m", "unique")
							if source == "remote" {
								git("push", "origin", name)
							}
						}
						expected := git("rev-parse", "HEAD")
						git("checkout", "master")
						if source == "remote" {
							git("branch", "-D", name)
						}
						c := &protocol.DemandContext{Interaction: true, ExecutionMode: mode, WorkspaceKey: fixtureRun, DemandID: entry, DaemonID: "device", ResourceID: "res", Branch: name, RunID: fixtureRun}
						state := t.TempDir()
						open := func() *demandWorkspace {
							w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: name}, RunID: c.RunID}
							if e := w.openManaged(t.Context(), state, c); e != nil {
								t.Fatal(e)
							}
							return w
						}
						w := open()
						if w.BaseSHA != expected || mode == "worktree" && (w.Tree == root || git("branch", "--show-current") != "master") {
							t.Fatal(w)
						}
						if source == "remote" {
							upstream, err := w.git(t.Context(), "rev-parse", "--symbolic-full-name", "@{upstream}")
							if err != nil || upstream != "refs/remotes/origin/"+name {
								t.Fatal("missing upstream", upstream, err)
							}
						}
						c.BaseSHA = expected
						if open().Tree != w.Tree {
							t.Fatal("lost binding")
						}
						if _, e := w.git(t.Context(), "switch", "-c", "drift"); e != nil {
							t.Fatal(e)
						}
						if e := w.openManaged(t.Context(), state, c); e == nil {
							t.Fatal("drift")
						}
					})
				}
			}
		}
	}
}

func TestManagedBranchGuard(t *testing.T) {
	for _, kind := range []string{"offline", "busy", "collision", "symlink", "dirty", "ignore", "tracked", "nested"} {
		t.Run(kind, func(t *testing.T) {
			root := directRepo(t)
			w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: "FD-123"}, RunID: fixtureRun}
			git := func(args ...string) string {
				v, e := w.git(t.Context(), args...)
				if e != nil {
					t.Fatal(args, e)
				}
				return v
			}
			switch kind {
			case "offline":
				git("remote", "set-url", "origin", filepath.Join(root, "missing.git"))
			case "busy":
				git("worktree", "add", "-b", w.Branch, filepath.Join(t.TempDir(), "occupied"))
			case "collision":
				git("switch", "-c", w.Branch)
				fakeDirectMember(t, root, constitutionPath, "tracked")
				git("add", constitutionPath)
				git("commit", "-m", "policy")
				git("switch", "master")
				fakeDirectMember(t, root, constitutionPath, "mine")
			case "symlink":
				if e := os.Symlink(t.TempDir(), filepath.Join(root, ".specify")); e != nil {
					t.Fatal(e)
				}
			case "ignore":
				fakeDirectMember(t, root, ".gitignore", "mine\n")
			case "dirty":
				git("switch", "-c", w.Branch)
				fakeDirectMember(t, root, "button", "target")
				git("commit", "-am", "target changes the same file")
				git("switch", "master")
				fakeDirectMember(t, root, "button", "mine")
			case "tracked":
				fakeDirectMember(t, root, ".multica/a", "tracked")
				git("add", ".multica/a")
				git("commit", "-m", "tracked")
			case "nested":
				fakeDirectMember(t, root, ".specify/memory/.gitignore", "!open.txt\n")
				fakeDirectMember(t, root, ".specify/memory/open.txt", "private")
			}
			c := &protocol.DemandContext{Interaction: true, ExecutionMode: "in_place", WorkspaceKey: fixtureRun, Branch: w.Branch, RunID: fixtureRun}
			e := w.openManaged(t.Context(), t.TempDir(), c)
			if kind == "nested" {
				if e != nil || w.ensureConfig(t.Context(), c) == nil {
					t.Fatal("nested exception", e)
				}
			} else if e == nil || git("branch", "--show-current") != "master" {
				t.Fatal("unsafe branch", e)
			}
		})
	}
}
