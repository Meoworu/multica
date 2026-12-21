package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGeneralWorkspace(t *testing.T) {
	root := directRepo(t)
	w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Issue: fixtureIssue, Branch: "general/" + fixtureIssue}, RunID: fixtureRun, FeatureRel: "specs/general-" + fixtureIssue}
	ctx := t.Context()
	fakeDirectMember(t, root, "dirty", "not owned")
	if w.prepareGeneral(ctx) == nil {
		t.Fatal("accepted dirty checkout")
	}
	if e := os.Remove(filepath.Join(root, "dirty")); e != nil {
		t.Fatal(e)
	}
	if e := w.prepareGeneral(ctx); e != nil {
		t.Fatal(e)
	}
	before, e := w.generalSnapshot(ctx)
	if e != nil {
		t.Fatal(e)
	}
	fakeDirectMember(t, root, w.FeatureRel+"/spec.md", "AC-1")
	next, e := w.generalSnapshot(ctx)
	if e != nil || next.Inputs == before.Inputs || next.Tree != before.Tree {
		t.Fatal(next, e)
	}
	fakeDirectMember(t, root, "new.txt", "hello")
	last, e := w.generalSnapshot(ctx)
	if e != nil || last.Tree == before.Tree || last.Diff == "" {
		t.Fatal(last, e)
	}
}

func TestGeneralEvidence(t *testing.T) {
	r := generalResult{Summary: "ready", Items: []protocol.GeneralItem{{ID: "AC-1"}}}
	if r.valid("product") != nil || r.valid("planning") == nil {
		t.Fatal("mapping")
	}
	r.Items[0].Task = "T001"
	if r.valid("planning") != nil || r.valid("develop") == nil {
		t.Fatal("verification")
	}
}

type generalTransport chan protocol.DemandReport

func (reports generalTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/demand") {
		var x protocol.DemandReport
		if e := json.NewDecoder(r.Body).Decode(&x); e != nil {
			return nil, e
		}
		reports <- x
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
}

func TestGeneralHandoff(t *testing.T) {
	root := directRepo(t)
	reports := make(generalTransport, 10)
	d := &Daemon{client: NewClient("https://fixture.invalid"), cfg: Config{LocalControl: true, LocalWorkspace: "ws", DaemonID: "mac", LocalStateDir: t.TempDir()}}
	d.client.client.Transport = reports
	d.client.SetToken("fixture")
	ref, _ := json.Marshal(localDirectoryRef{LocalPath: root, DaemonID: "mac", ExecutionMode: "in_place"})
	c := &protocol.DemandContext{General: true, GeneralCapability: protocol.GeneralCapability, Version: protocol.DemandVersion, Command: protocol.DemandExecute, Branch: "remote-only", RunID: fixtureRun, FeatureRel: "specs/general-" + fixtureIssue, Epoch: 1, Revision: 1, WorkspaceID: "ws", ProjectID: "project", IssueID: fixtureIssue, DaemonID: "mac", ResourceID: "resource"}
	task := Task{DispatchedAt: "generation", WorkspaceID: "ws", ProjectID: "project", IssueID: fixtureIssue, RuntimeID: "rt", Agent: &AgentData{Name: "fixture"}, Demand: c, ProjectResources: []ProjectResourceData{{ID: "resource", ResourceType: "local_directory", ResourceRef: ref}}}
	d.runner = taskRunnerFunc(func(ctx context.Context, tas Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		env := tas.directEnv
		item := protocol.GeneralItem{ID: "AC-1", Task: "T001", Result: "pass", Evidence: "fixture"}
		out := generalResult{Summary: "ready", Items: []protocol.GeneralItem{item}}
		switch c.Phase {
		case "product":
			fakeDirectMember(t, root, c.FeatureRel+"/spec.md", "AC-1")
		case "planning":
			for _, n := range []string{"plan.md", "tasks.md", "analysis.md"} {
				fakeDirectMember(t, root, c.FeatureRel+"/"+n, "T001 AC-1")
			}
		case "develop":
			fakeDirectMember(t, root, "button", "implementation")
		case "review":
			if tas.generalReviewDir == "" || tas.generalReviewDir == root || !demandClean(env["QSPEC_REVIEW_DIFF"]) {
				t.Fatal("missing isolated review")
			}
			if _, e := os.Stat(filepath.Join(tas.generalReviewDir, ".git")); !os.IsNotExist(e) {
				t.Fatal("exposed git")
			}
			b, e := os.ReadFile(filepath.Join(tas.generalReviewDir, "button"))
			if e != nil || string(b) != "implementation" {
				t.Fatal(string(b), e)
			}
			out.TaskID = c.TaskID
			out.Head = c.BaseSHA
			out.Tree = c.PreviousTree
			out.Report = "no findings\nGATE: PASS"
			out.Verdict = "PASS"
		default:
			t.Fatal("unexpected agent run")
		}
		data, _ := json.Marshal(out)
		return TaskResult{Status: "completed"}, os.WriteFile(env["QSPEC_RESULT_FILE"], data, 0600)
	})
	for _, step := range []struct{ phase, role, skills string }{{"product", "product", "specify clarify"}, {"planning", "planning", "plan tasks analyze"}, {"develop", "developer", "implement"}, {"review", "review", "review-gate-review"}, {"recheck", "review", "review-gate-review"}, {"confirm", "review", "review-gate-review"}} {
		c.Phase = step.phase
		c.RoleKey = "general-" + step.role
		c.TaskID = step.phase
		task.ID = c.TaskID
		task.Agent.SkillRefs = nil
		for _, s := range strings.Fields(step.skills) {
			task.Agent.SkillRefs = append(task.Agent.SkillRefs, SkillRefData{Name: "gflight-speckit-general-" + s, SnapshotID: "snapshot"})
		}
		if c.Phase == "confirm" {
			c.DecisionID = "123"
		}
		_, e := d.runGeneral(t.Context(), task, "codex", 0, slog.Default())
		if e != nil {
			t.Fatal(step.phase, e)
		}
		if len(reports) == 0 {
			t.Fatal("missing report")
		}
		if c.Phase == "product" && (<-reports).Outcome != "prepared" {
			t.Fatal("missing prepare")
		}
		if len(reports) == 0 {
			t.Fatal("missing result")
		}
		x := <-reports
		var ev protocol.GeneralEvidence
		if e := json.Unmarshal(x.Evidence, &ev); e != nil || x.Outcome != "completed" || ev.Tree == "" || ev.Inputs == "" {
			t.Fatal(x, e)
		}
		if c.Phase == "review" && (!ev.Isolated || ev.Review == nil || ev.Review.Verdict != "PASS") {
			t.Fatal(ev)
		}
		if c.Phase == "confirm" && ev.DecisionID != "123" {
			t.Fatal(ev)
		}
		c.PreviousTree = ev.Tree
		c.PreviousInputs = ev.Inputs
		c.BaseSHA = x.BaseSHA
		c.Revision++
	}
	fakeDirectMember(t, root, "other", "external")
	if _, e := d.runGeneral(t.Context(), task, "codex", 0, slog.Default()); e != errCandidate {
		t.Fatal("stale candidate", e)
	}
}

func TestGeneralReviewRejectsStaleOrAmbiguousGate(t *testing.T) {
	c := &protocol.DemandContext{TaskID: "review", BaseSHA: "head"}
	ev := protocol.GeneralEvidence{Tree: "tree", Inputs: "evidence"}
	r := generalResult{TaskID: "review", Head: "head", Tree: "tree", Verdict: "PASS", Report: "no findings\nGATE: PASS"}
	for _, change := range []func(*generalResult){
		func(v *generalResult) { v.TaskID = "old" },
		func(v *generalResult) { v.Tree = "other" },
		func(v *generalResult) { v.Report = "GATE: BLOCKED\nGATE: PASS" },
		func(v *generalResult) { v.Verdict = "BLOCKED" },
	} {
		bad := r
		change(&bad)
		if bad.review(c, &ev) == nil || ev.Isolated {
			t.Fatal("accepted stale or ambiguous report", bad)
		}
	}
}

func TestGeneralSkillsRequirePinnedRole(t *testing.T) {
	task := Task{Demand: &protocol.DemandContext{RoleKey: "general-review", Phase: "review"}, Agent: &AgentData{SkillRefs: []SkillRefData{{Name: "gflight-speckit-general-review-gate-review"}}}}
	if generalSkills(task) {
		t.Fatal("unpinned skill")
	}
	task.Agent.SkillRefs[0].SnapshotID = "pinned"
	if !generalSkills(task) {
		t.Fatal("valid review binding")
	}
	task.Agent.SkillRefs = append(task.Agent.SkillRefs, SkillRefData{Name: "another-skill", SnapshotID: "pinned"})
	if generalSkills(task) {
		t.Fatal("unexpected skill")
	}
}

func TestGeneralBranchSafety(t *testing.T) {
	root := directRepo(t)
	ctx := t.Context()
	git := func(args ...string) string {
		t.Helper()
		out, e := demandGit(ctx, root, nil, args...)
		if e != nil {
			t.Fatal(args, e)
		}
		return out
	}
	w := &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Issue: fixtureIssue, Branch: "topic"}, RunID: fixtureRun, FeatureRel: "specs/general-" + fixtureIssue}
	reject := func() {
		t.Helper()
		if w.prepareGeneral(ctx) == nil || git("branch", "--show-current") != "master" {
			t.Fatal("changed checkout")
		}
	}
	fakeDirectMember(t, root, "specs/other/spec.md", "prior")
	git("add", "specs")
	reject()
	git("commit", "-qm", "other specification")
	git("branch", "topic")
	other := filepath.Join(filepath.Dir(root), "occupied")
	git("worktree", "add", other, "topic")
	reject()
	git("worktree", "remove", other)
	fakeDirectMember(t, root, ".git/MERGE_HEAD", git("rev-parse", "HEAD"))
	reject()
	if e := os.Remove(filepath.Join(root, ".git", "MERGE_HEAD")); e != nil {
		t.Fatal(e)
	}
	if e := w.prepareGeneral(ctx); e != nil || git("branch", "--show-current") != "topic" || w.BaseSHA != git("rev-parse", "HEAD") {
		t.Fatal("existing branch", e)
	}
	if b, e := os.ReadFile(filepath.Join(root, "specs/other/spec.md")); e != nil || string(b) != "prior" {
		t.Fatal("overwrote prior specification")
	}
	if e := os.Symlink(filepath.Join(root, "button"), filepath.Join(root, w.FeatureRel, "outside")); e != nil {
		t.Fatal(e)
	}
	if _, e := w.generalInputs(); e == nil {
		t.Fatal("followed external link")
	}
}

func TestGeneralPrepareReceiptRetry(t *testing.T) {
	root := directRepo(t)
	state := t.TempDir()
	c := &protocol.DemandContext{ResourceID: "original"}
	w := demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Issue: fixtureIssue, Branch: "remote-only"}, RunID: fixtureRun, FeatureRel: "specs/general-" + fixtureIssue}
	attempt := func() (protocol.GeneralEvidence, string, error) {
		fresh := w
		return fresh.prepareGeneralRun(t.Context(), state, c)
	}
	first, path, err := attempt()
	if err != nil {
		t.Fatal(err)
	}
	again, other, err := attempt()
	if err != nil || path != other || again.Tree != first.Tree || again.Inputs != first.Inputs {
		t.Fatal("failed to resume prepared checkout", err)
	}
	c.ResourceID = "other"
	if _, _, err = attempt(); err == nil {
		t.Fatal("adopted another resource")
	}
	c.ResourceID = "original"
	fakeDirectMember(t, root, w.FeatureRel+"/spec.md", "outside")
	if _, _, err = attempt(); err == nil {
		t.Fatal("accepted changed inputs")
	}
}

func TestGeneralDiffStaysLocal(t *testing.T) {
	root := directRepo(t)
	w := demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Issue: fixtureIssue, Branch: "remote-only"}, RunID: fixtureRun, FeatureRel: "specs/general-" + fixtureIssue}
	if err := w.prepareGeneral(t.Context()); err != nil {
		t.Fatal(err)
	}
	fakeDirectMember(t, root, "large.html", strings.Repeat("<a>", 120000))
	ev, err := w.generalSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(ev.Diff)
	wire, err := json.Marshal(ev)
	if err != nil || len(raw) <= 1<<20 || len(wire) > 1024 || ev.DiffBytes != len(ev.Diff) || ev.DiffDigest != demandDigest([]byte(ev.Diff)) {
		t.Fatal("diff transfer", len(raw), len(wire), err)
	}
}
