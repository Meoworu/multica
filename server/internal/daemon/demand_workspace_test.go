package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	v, e := demandGit(t.Context(), dir, nil, args...)
	if e != nil {
		t.Fatalf("git %v: %v", args, e)
	}
	return v
}
func fixtureWrite(t *testing.T, path, body string) {
	t.Helper()
	if e := os.WriteFile(path, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
}
func demandFixture(t *testing.T) (string, string, *protocol.DemandContext) {
	t.Helper()
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	src := filepath.Join(dir, "src")
	fixtureGit(t, dir, "init", "--bare", "--initial-branch=master", "remote.git")
	fixtureGit(t, dir, "init", "--initial-branch=master", "src")
	fixtureGit(t, src, "config", "user.name", "Fixture")
	fixtureGit(t, src, "config", "user.email", "fixture@example.org")
	fixtureGit(t, src, "remote", "add", "origin", filepath.Join(dir, "remote.git"))
	fixtureWrite(t, src+"/button", "first\n2\n3\n4\n5\n6\n7\nlast\n")
	fixtureWrite(t, src+"/.gitignore", "specs/\nnode_modules/\n")
	fixtureGit(t, src, "add", "button", ".gitignore")
	fixtureGit(t, src, "commit", "-m", "fixture")
	fixtureGit(t, src, "push", "origin", "master", "HEAD:refs/heads/existing")
	fixtureWrite(t, src+"/button", "owner")
	return dir, src, &protocol.DemandContext{DemandID: uuid.NewString(), PMO: "FD-12345", Branch: "FD-12345", Remote: "origin", IssueID: uuid.NewString(), SnapshotID: uuid.NewString(), Command: "prepare", Phase: "prepare", TaskID: uuid.NewString(), Epoch: 1}
}
func TestDemandWorkspaceLifecycle(t *testing.T) {
	base, source, c := demandFixture(t)
	ctx := t.Context()
	w, unlock, e := openDemand(ctx, base, source, c)
	if e != nil {
		t.Fatal(e)
	}
	if s, e := os.ReadFile(w.Tree + "/button"); e != nil || string(s) == "owner" {
		t.Fatal("owner changes leaked")
	}
	wait, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if _, _, e = openDemand(wait, base, source, c); e == nil || !errors.Is(e, context.DeadlineExceeded) && wait.Err() == nil {
		t.Fatalf("writer exclusion: %v", e)
	}
	other := *c
	other.DemandID = uuid.NewString()
	if _, _, e = openDemand(ctx, base, source, &other); e == nil {
		t.Fatal("occupied branch allowed")
	}
	other.DemandID = uuid.NewString()
	other.Branch = "existing"
	w2, free, e := openDemand(ctx, base, source, &other)
	if e != nil {
		t.Fatal(e)
	}
	defer free()
	if w2.Tree == w.Tree || w2.BaseSHA != w.BaseSHA {
		t.Fatal("unexpected branch resolution")
	}
	fixtureWrite(t, w.Tree+"/button", "squad")
	unlock()
	c.TaskID = uuid.NewString()
	c.Epoch++
	c.Command = "execute"
	c.Phase = "materials"
	next, release, e := openDemand(ctx, base, source, c)
	if e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(next.Tree + "/button"); e != nil || string(b) != "squad" {
		t.Fatal("handoff lost edits")
	}
	if env, e := next.memberEnv(c); e != nil || env["QSPEC_MULTICA_RUN"] != "new" {
		t.Fatal(e)
	}
	if _, e = next.memberEnv(c); !errors.Is(e, errRun) {
		t.Fatal("duplicate registration")
	}
	release()
	c.Epoch--
	if _, _, e = openDemand(ctx, base, source, c); e == nil {
		t.Fatal("old epoch accepted")
	}
	if b, e := os.ReadFile(source + "/button"); e != nil || string(b) != "owner" {
		t.Fatal("owner state damaged")
	}
}

func TestDemandDeliveryAndRecovery(t *testing.T) {
	for _, mode := range []string{"manual", "automation"} {
		t.Run(mode, func(t *testing.T) {
			base, src, c := demandFixture(t)
			ctx := t.Context()
			w, unlock, e := openDemand(ctx, base, src, c)
			if e != nil {
				t.Fatal(e)
			}
			defer unlock()
			w.RunID = uuid.NewString()
			w.FeatureRel = "specs/" + c.PMO
			if e = os.MkdirAll(w.runDir(), 0700); e != nil {
				t.Fatal(e)
			}
			fixtureWrite(t, w.Tree+"/button", "update\n2\n3\n4\n5\n6\n7\nlast\n")
			fixtureGit(t, w.Tree, "add", "button")
			tree := fixtureGit(t, w.Tree, "write-tree")
			fixtureGit(t, w.Tree, "restore", "--staged", "button")
			scope, e := w.scope(ctx, tree)
			if e != nil {
				t.Fatal(e)
			}
			a := &protocol.DemandApproval{ActorID: "owner", Choice: "approve", Head: w.Head, CandidateTree: tree, ReportDigest: demandDigest([]byte("report")), FinalDigest: demandDigest([]byte("final")), PublishScope: demandMapDigest(scope), Acceptance: mode}
			c.Approval = a
			f := demandFinal{RunID: w.RunID, Head: a.Head, Branch: c.Branch, CandidateTree: tree, AcceptanceReceiptDigest: a.ReportDigest, FinalDigest: a.FinalDigest, IncludedPaths: []string{"button"}}
			if e = demandSave(w.runDir()+"/flash-final.json", f); e != nil {
				t.Fatal(e)
			}
			a.FinalDigest = "stale"
			if _, e = w.deliver(ctx, c); !errors.Is(e, errCandidate) {
				t.Fatal("stale authorization accepted")
			}
			a.FinalDigest = f.FinalDigest
			calls := 0
			w.adapter.beta = func(ctx context.Context, tree, run, sha string) (string, error) {
				calls++
				return "beta-1", demandSave(run+"/speckit-fe-beta.json", map[string]string{"channelId": "beta-1", "commitSha": sha})
			}
			if mode == "automation" {
				// Interrupt delivery after the branch has advanced but before the index is synchronized.
				feature := fixtureGit(t, w.Tree, "commit-tree", tree, "-p", a.Head, "-m", "interrupted")
				action := demandAction{Feature: feature, Approval: demandMapDigest(*a), Status: "committing"}
				if err := demandSave(filepath.Join(w.home(), "delivery.json"), action); err != nil {
					t.Fatal(err)
				}
				fixtureGit(t, w.Tree, "update-ref", "HEAD", feature, a.Head)
				w.Head = feature
				if err := w.save(); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "manual" {
				fixtureGit(t, base, "clone", base+"/remote.git", "sibling")
				sibling := base + "/sibling"
				fixtureWrite(t, sibling+"/button", "first\n2\n3\n4\n5\n6\n7\nnew last\n")
				fixtureGit(t, sibling, "-c", "user.name=Other", "-c", "user.email=other@example.org", "commit", "-am", "master change")
				fixtureGit(t, sibling, "push", "origin", "master")
				evidence, err := w.deliver(ctx, c)
				if err == nil || err.Error() != "local_review_required" || evidence["reconfirmed_commit"] != w.Head {
					t.Fatalf("expected reconfirmation: %v %v", evidence, err)
				}
				a.ReconfirmedCommit = w.Head
			}
			if _, e = w.deliver(ctx, c); e != nil {
				t.Fatal(e)
			}
			tip := fixtureGit(t, w.Tree, "rev-parse", "HEAD")
			if _, e = w.deliver(ctx, c); e != nil {
				t.Fatal(e)
			}
			if mode == "manual" && calls != 1 || mode == "automation" && calls != 0 {
				t.Fatal("wrong Beta calls")
			}
			if tip != fixtureGit(t, base+"/remote.git", "rev-parse", c.Branch) {
				t.Fatal("remote tip mismatch")
			}
			if !strings.HasPrefix(fixtureGit(t, src, "status", "--short"), " M button") {
				t.Fatal("owner state changed")
			}
			files := map[string][]byte{}
			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				name := r.URL.Query().Get("relative_path")
				if r.Method == "POST" {
					files[name], _ = io.ReadAll(r.Body)
					json.NewEncoder(rw).Encode(map[string]string{"attachment_id": "fixture"})
				} else {
					rw.Write(files[name])
				}
			}))
			defer srv.Close()
			d := Daemon{client: NewClient(srv.URL)}
			d.client.SetToken("daemon-test")
			task := Task{ID: c.TaskID, Demand: c, AuthToken: "mat_test"}
			patch := filepath.Join(w.runDir(), "review.diff")
			fixtureWrite(t, patch, "patch")
			binding := map[string]string{"runId": w.RunID, "branch": w.Branch, "head": w.BaseSHA, "candidateTree": tree, "patchDigest": demandDigest([]byte("patch"))}
			if err := demandSave(filepath.Join(w.runDir(), "review-round.json"), map[string]any{"binding": binding}); err != nil {
				t.Fatal(err)
			}
			w.Materials = map[string]string{w.FeatureRel + "/materials/missing": demandDigest([]byte("missing"))}
			if _, err := d.archiveDemand(ctx, w, task); err == nil {
				t.Fatal("missing material accepted")
			}
			w.Materials = nil
			if _, e = d.archiveDemand(ctx, w, task); e != nil {
				t.Fatal(e)
			}
			for name := range files {
				if strings.HasSuffix(name, "review.diff") {
					t.Fatal("uploaded source patch")
				}
			}
			fixtureWrite(t, patch, "edited")
			if e = w.release(ctx); e == nil {
				t.Fatal("deleted changed patch")
			}
			fixtureWrite(t, patch, "patch")
			fixtureWrite(t, w.Tree+"/unknown", "retain")
			if e = w.release(ctx); e == nil {
				t.Fatal("deleted unknown content")
			}
			if e = os.Remove(w.Tree + "/unknown"); e != nil {
				t.Fatal(e)
			}
			cache := filepath.Join(w.home(), "cache", "phase-test")
			if err := os.MkdirAll(cache, 0700); err != nil {
				t.Fatal(err)
			}
			fixtureWrite(t, filepath.Join(cache, "build"), "registered")
			for name, data := range map[string]any{
				"phase-test.intent.json": map[string]string{"dir": "phase-test", "task": c.TaskID},
				"phase-test.json":        map[string]string{"build": demandDigest([]byte("registered"))},
			} {
				if err := demandSave(filepath.Join(w.home(), name), data); err != nil {
					t.Fatal(err)
				}
			}
			fixtureWrite(t, filepath.Join(cache, "build"), "different")
			if e = w.release(ctx); e == nil {
				t.Fatal("modified cache accepted")
			}
			fixtureWrite(t, filepath.Join(cache, "build"), "registered")
			var archived demandArchive
			if demandRead(filepath.Join(w.home(), "archive.json"), &archived) != nil {
				t.Fatal("archive missing")
			}
			if _, e = w.cleanupPlan(ctx, archived); e != nil {
				t.Fatal(e)
			}
			// Simulate exit after unlink, before the next journal write.
			if e = os.Remove(filepath.Join(w.Tree, archived.Items[0].Path)); e != nil {
				t.Fatal(e)
			}
			if e = w.release(ctx); e != nil {
				t.Fatal(e)
			}
			if _, err := os.Lstat(filepath.Join(cache, "build")); !os.IsNotExist(err) {
				t.Fatal("retained registered build")
			}
			if e = w.release(ctx); e != nil {
				t.Fatal("release replay", e)
			}
			if tip != fixtureGit(t, src, "rev-parse", c.Branch) {
				t.Fatal("lost branch")
			}
		})
	}
}

func TestDemandDependencyIsolation(t *testing.T) {
	base, src, c := demandFixture(t)
	bin := t.TempDir()
	node := filepath.Join(bin, "node")
	if err := os.WriteFile(node, []byte("#!/bin/sh\necho v22.1.0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, dir := range []string{".multica", "node_modules"} {
		if e := os.Mkdir(filepath.Join(src, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	fixtureWrite(t, src+"/.multica/worktree.toml", "cow = [\"node_modules\"]\n")
	fixtureWrite(t, src+"/package.json", "{}")
	fixtureWrite(t, src+"/pnpm-lock.yaml", "lockfileVersion: '9.0'")
	fixtureWrite(t, src+"/node_modules/fixture.js", "source")
	fixtureGit(t, src, "add", ".multica/worktree.toml", "package.json", "pnpm-lock.yaml")
	fixtureGit(t, src, "commit", "-m", "fixture dependency")
	fixtureGit(t, src, "push", "origin", "master")
	ctx := t.Context()
	var trees []*demandWorkspace
	for _, branch := range []string{"FD-12000", "FD-12001"} {
		c.DemandID = uuid.NewString()
		c.Branch = branch
		w, release, e := openDemand(ctx, base, src, c)
		if e != nil {
			t.Fatal(e)
		}
		defer release()
		if e = w.dependencies(ctx); e != nil {
			t.Fatal(e)
		}
		trees = append(trees, w)
	}
	fixtureWrite(t, node, "#!/bin/sh\necho v20.0.0\n")
	if trees[0].dependencies(ctx) == nil {
		t.Fatal("runtime drift ignored")
	}
	fixtureWrite(t, node, "#!/bin/sh\necho v22.1.0\n")
	fixtureWrite(t, trees[0].Tree+"/node_modules/fixture.js", "edited")
	if !errors.Is(trees[0].dependencies(ctx), errDependency) {
		t.Fatal("mutated dependency accepted")
	}
	if e := trees[1].dependencies(ctx); e != nil {
		t.Fatal(e)
	}
	fixtureWrite(t, trees[1].Tree+"/pnpm-lock.yaml", "different")
	if !errors.Is(trees[1].dependencies(ctx), errDependency) {
		t.Fatal("changed lockfile accepted")
	}
}

func TestDemandGuardUnavailable(t *testing.T) {
	d := &Daemon{}
	for _, provider := range []string{"claude", "codex", "unknown"} {
		if d.demandAdapters[provider].ready() {
			t.Fatal("uncertified adapter enabled")
		}
	}
}

func TestDemandPrepareRetry(t *testing.T) {
	base, source, c := demandFixture(t)
	fixtureGit(t, source, "remote", "set-url", "origin", filepath.Join(base, "offline.git"))
	if _, _, err := openDemand(t.Context(), base, source, c); err == nil {
		t.Fatal("offline prepare succeeded")
	}
	fixtureGit(t, source, "remote", "set-url", "origin", filepath.Join(base, "remote.git"))
	c.TaskID = uuid.NewString()
	c.Epoch++
	_, release, err := openDemand(t.Context(), base, source, c)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestDemandPreserveIgnoredMaterial(t *testing.T) {
	base, src, c := demandFixture(t)
	w, unlock, err := openDemand(t.Context(), base, src, c)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, dir := range []string{src, w.Tree} {
		if err := os.Mkdir(filepath.Join(dir, "specs"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	fixtureWrite(t, src+"/specs/input", "upstream")
	fixtureWrite(t, w.Tree+"/specs/input", "retained")
	fixtureGit(t, src, "add", "-f", "specs/input")
	fixtureGit(t, src, "commit", "-m", "add conflicting path")
	fixtureGit(t, src, "push", "origin", "master")
	action := demandAction{Feature: w.Head}
	if w.mergeMaster(t.Context(), &action) == nil {
		t.Error("accepted a collision with ignored material")
	}
	if data, err := os.ReadFile(w.Tree + "/specs/input"); err != nil || string(data) != "retained" {
		t.Fatal("lost ignored material")
	}
}

func TestDemandArchiveAcceptanceFiles(t *testing.T) {
	w := demandWorkspace{RunID: uuid.NewString(), FeatureRel: "specs/FD-1"}
	w.Tree, _ = filepath.EvalSymlinks(t.TempDir())
	w.Issue = "issue"
	prefix := w.FeatureRel + "/runs/" + w.RunID + "/"
	folder := prefix + "ui-rounds/1/"
	if err := os.MkdirAll(filepath.Join(w.Tree, folder), 0700); err != nil {
		t.Fatal(err)
	}
	report := folder + "ui-session-report.json"
	session := folder + "ui-case-session.json"
	attachment := prefix + "manual-evidence/" + strings.Repeat("a", 32) + ".png"
	manual := prefix + "manual-delivery-report.json"
	for _, rel := range []string{report, session, attachment, manual} {
		if !demandArtifact(&w, rel) {
			t.Fatal(rel)
		}
	}
	if demandArtifact(&w, prefix+"manual-evidence-inbox/file.png") || demandArtifact(&w, prefix+"ui-rounds/1/unrelated.json") {
		t.Fatal("unregistered file")
	}
	if err := demandSave(filepath.Join(w.Tree, session), map[string]any{"runId": w.RunID, "reportPath": report, "reportDigest": "ui", "identity": map[string]string{"issue": w.Issue, "round": "1"}}); err != nil {
		t.Fatal(err)
	}
	if err := demandSave(filepath.Join(w.Tree, manual), map[string]any{"items": []any{map[string]any{"evidence": []any{map[string]string{"path": attachment, "digest": "image"}}}}}); err != nil {
		t.Fatal(err)
	}
	items := []demandArchiveItem{{Path: session, SHA: "session"}, {Path: report, SHA: "ui"}, {Path: manual, SHA: "report"}, {Path: attachment, SHA: "image"}}
	if !w.validAcceptanceFiles(items) {
		t.Fatal("bound evidence rejected")
	}
	if w.validAcceptanceFiles(items[:3]) {
		t.Fatal("missing manual evidence")
	}
	items[1].SHA = "changed"
	if w.validAcceptanceFiles(items) {
		t.Fatal("changed UI report")
	}
}
