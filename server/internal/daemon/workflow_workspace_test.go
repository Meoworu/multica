package daemon

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowWorkspace(t *testing.T) {
	ctx := t.Context()
	if w, err := prepareWorkflowWorkspace(ctx, "", nil, workflowCheckout{}); err != nil || w != nil {
		t.Fatal("non-Git task needs no checkout")
	}
	for _, mode := range []string{"in_place", "worktree"} {
		t.Run(mode, func(t *testing.T) {
			root, _ := workflowTestRepo(t)
			state := t.TempDir()
			a := &localDirectoryAssignment{RealPath: root, AbsPath: root, Ref: localDirectoryRef{DaemonID: "device", ExecutionMode: mode}}
			spec := workflowCheckout{Project: "project", Issue: "issue", Cycle: "7cc857d6-7506-4cf4-a3d5-e6fd31083eb7", Device: "device", Resource: "repo"}
			open := func() (*checkoutWorkspace, error) { return prepareWorkflowWorkspace(ctx, state, a, spec) }
			if w, err := open(); err != nil || w != nil {
				t.Fatal("missing branch created a writable directory")
			}
			spec.Branch = "feature"
			if _, err := prepareWorkflowWorkspace(ctx, state, nil, spec); err == nil {
				t.Fatal("missing directory grant")
			}
			spec.Device = "other"
			if _, err := open(); err == nil {
				t.Fatal("wrong device")
			}
			spec.Device = "device"
			if _, err := open(); err == nil {
				t.Fatal("no write intent")
			}
			spec.Write = true
			spec.Cycle = "../escape"
			if _, err := open(); err == nil {
				t.Fatal("cycle escaped state root")
			}
			spec.Cycle = "7cc857d6-7506-4cf4-a3d5-e6fd31083eb7"
			if _, err := checkoutGit(ctx, root, nil, "branch", spec.Branch); err != nil {
				t.Fatal(err)
			}
			user := filepath.Join(root, "notes")
			if err := os.WriteFile(user, []byte("user"), 0600); err != nil {
				t.Fatal(err)
			}
			w, err := open()
			if err != nil {
				t.Fatal(err)
			}
			if (w.Tree == root) != (mode == "in_place") {
				t.Fatal(w.Tree)
			}
			work := filepath.Join(w.Tree, "draft")
			if err := os.WriteFile(work, []byte("pending"), 0600); err != nil {
				t.Fatal(err)
			}
			again, err := open()
			if err != nil || again.Tree != w.Tree || again.BaseSHA != w.BaseSHA {
				t.Fatal(again, err)
			}
			for path, want := range map[string]string{work: "pending", user: "user"} {
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Fatal(path, err)
				}
			}
			spec.Issue = "other"
			if _, err := open(); err == nil {
				t.Fatal("cross-issue reuse")
			}
			spec.Issue = "issue"
			if _, err := w.git(ctx, "switch", "-c", "unrelated"); err != nil {
				t.Fatal(err)
			}
			if _, err := open(); err == nil {
				t.Fatal("silently changed branch")
			}
		})
	}
}

func TestWorkflowLargePatch(t *testing.T) {
	root, _ := workflowTestRepo(t)
	git := func(args ...string) string {
		t.Helper()
		out, err := checkoutGit(t.Context(), root, nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	base := git("rev-parse", "HEAD")
	for name, body := range map[string]string{"first": strings.Repeat("abc123\n", 90000), "middle": string([]byte{0, 1, 2}), "zz-last": "end-of-review"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "--", "first", "middle", "zz-last")
	tree := git("write-tree")
	patch, err := openWorkflowPatch(t.Context(), root, base, tree)
	if err != nil {
		t.Fatal(err)
	}
	defer patch.Close()
	if patch.Size <= 512<<10 || !patch.Binary {
		t.Fatal(patch.Size, patch.Binary)
	}
	var b strings.Builder
	for offset := int64(0); offset < patch.Size; {
		part, err := patch.ReadChunk(offset)
		if err != nil || len(part) == 0 || len(part) > 512<<10 {
			t.Fatal(offset, err)
		}
		offset += int64(len(part))
		b.Write(part)
	}
	if !strings.Contains(b.String(), "+end-of-review") {
		t.Fatal("missing last file")
	}
	ref, err := patch.transport()
	if err != nil || len(ref) > 512<<10 || !strings.HasPrefix(ref, localPatchPrefix) {
		t.Fatal("transport", err)
	}
	w := checkoutWorkspace{checkoutIdentity: checkoutIdentity{Tree: root}, BaseSHA: base}
	target := filepath.Join(root, "review.diff")
	if err := w.writeReviewDiff(t.Context(), tree, ref, target); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != b.String() {
		t.Fatal("incomplete local review", err)
	}
	if err := w.writeReviewDiff(t.Context(), tree, ref+"!", target); err == nil {
		t.Fatal("wrong reference")
	}
	if err := patch.file.Truncate(1); err != nil {
		t.Fatal(err)
	}
	if _, err := patch.ReadChunk(0); err == nil {
		t.Fatal("truncated patch marked complete")
	}
}

func TestWorkflowCheckoutNewBranch(t *testing.T) {
	root, remote := workflowTestRepo(t)
	ctx := t.Context()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := checkoutGit(ctx, dir, nil, args...)
		if err != nil {
			t.Fatal(args, err)
		}
		return out
	}
	base := git(root, "rev-parse", "HEAD")
	git(remote, "branch", "release/team")
	git(remote, "symbolic-ref", "HEAD", "refs/heads/release/team")
	git(root, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "local only")
	d := Daemon{cfg: Config{DaemonID: "device", LocalControl: true, LocalStateDir: t.TempDir()}}
	ref := localDirectoryRef{LocalPath: root, DaemonID: "device", ExecutionMode: "in_place"}
	raw, _ := json.Marshal(ref)
	task := Task{IssueID: "issue", ProjectID: "project", ProjectResources: []ProjectResourceData{{ID: "dir", ResourceType: localDirectoryResourceType, ResourceRef: raw}}, Checkout: &protocol.WorkflowCheckout{Branch: "feature", Cycle: "7cc857d6-7506-4cf4-a3d5-e6fd31083eb7", Project: "project", Resource: "dir", Device: "device"}}
	a, err := localDirectoryAssignmentForTask(task, d.cfg.DaemonID)
	if err != nil {
		t.Fatal(err)
	}
	git(remote, "symbolic-ref", "HEAD", "refs/heads/missing")
	if _, err := d.openTaskCheckout(ctx, task, a); err == nil {
		t.Fatal("accepted missing remote baseline")
	}
	git(remote, "symbolic-ref", "HEAD", "refs/heads/release/team")
	w, err := d.openTaskCheckout(ctx, task, a)
	if err != nil {
		t.Fatal(err)
	}
	if w.BaseSHA != base || git(root, "rev-parse", "HEAD") != base || git(root, "branch", "--show-current") != "feature" {
		t.Fatal("wrong checkout")
	}
}

func TestWorkflowCheckoutClaim(t *testing.T) {
	root, _ := workflowTestRepo(t)
	ctx := t.Context()
	d := Daemon{cfg: Config{DaemonID: "device", LocalControl: true, LocalStateDir: t.TempDir()}}
	ref := localDirectoryRef{LocalPath: root, DaemonID: "device", ExecutionMode: "in_place"}
	raw, _ := json.Marshal(ref)
	task := Task{IssueID: "issue", ProjectID: "project", ProjectResources: []ProjectResourceData{{ID: "dir", ResourceType: localDirectoryResourceType, ResourceRef: raw}}, Checkout: &protocol.WorkflowCheckout{Branch: "feature", Cycle: "7cc857d6-7506-4cf4-a3d5-e6fd31083eb7", Project: "project", Resource: "dir", Device: "device"}}
	a, err := localDirectoryAssignmentForTask(task, d.cfg.DaemonID)
	if err != nil {
		t.Fatal(err)
	}
	task.Checkout.Branch = ""
	if w, err := d.openTaskCheckout(ctx, task, a); err != nil || w != nil {
		t.Fatal("unselected checkout", err)
	}
	prompt, stop, err := d.serveBranchChoice(ctx, task, a)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	socket := strings.Split(prompt, "'")[1]
	selectBranch := func(branch string) (string, error) {
		data, err := exec.Command("curl", "-fsS", "--unix-socket", socket, "--data-raw", branch, "http://localhost/prepare").Output()
		return string(data), err
	}
	if _, err := selectBranch("main"); err == nil {
		t.Fatal("protected branch")
	}
	tree, err := selectBranch("feature")
	if err != nil {
		t.Fatal(err)
	}
	w, err := d.openTaskCheckout(ctx, task, a)
	if err != nil || w.Tree != tree {
		t.Fatal("choice lost", err)
	}
	task.Checkout.Branch = "feature"
	w, err = d.openTaskCheckout(ctx, task, a)
	if err != nil || w.Tree != root || w.Branch != "feature" {
		t.Fatal("explicit branch not prepared", err)
	}
	task.Checkout.Resource = "other"
	if _, err = d.openTaskCheckout(ctx, task, a); err == nil {
		t.Fatal("unbound folder accepted")
	}
	task.Checkout.Resource = "dir"
	task.ProjectID = "other"
	if _, err = d.openTaskCheckout(ctx, task, a); err == nil {
		t.Fatal("unrelated project accepted")
	}
}

func TestWorkflowPlainDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := Daemon{cfg: Config{DaemonID: "device", LocalControl: true, LocalStateDir: t.TempDir()}}
	raw, _ := json.Marshal(localDirectoryRef{LocalPath: root, DaemonID: "device", ExecutionMode: "in_place"})
	task := Task{IssueID: "issue", ProjectID: "project", ProjectResources: []ProjectResourceData{{ID: "dir", ResourceType: localDirectoryResourceType, ResourceRef: raw}}, Checkout: &protocol.WorkflowCheckout{Cycle: "7cc857d6-7506-4cf4-a3d5-e6fd31083eb7", Project: "project", Resource: "dir", Device: "device"}}
	a, err := localDirectoryAssignmentForTask(task, "device")
	if err != nil {
		t.Fatal(err)
	}
	w, err := d.openTaskCheckout(t.Context(), task, a)
	if err != nil || w == nil || w.Tree != root || w.Branch != "" {
		t.Fatalf("plain folder: %v %v", w, err)
	}
	task.Checkout.Branch = "new-feature"
	w, err = d.openTaskCheckout(t.Context(), task, a)
	if err != nil || w == nil || w.Tree != root || w.Branch != "" {
		t.Fatalf("plain folder with default branch: %v %v", w, err)
	}
}
