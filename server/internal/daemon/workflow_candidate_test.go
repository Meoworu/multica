package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkflowCandidateRecovery(t *testing.T) {
	ctx := t.Context()
	root, _ := workflowTestRepo(t)
	w := &checkoutWorkspace{checkoutIdentity: checkoutIdentity{Branch: "feature"}}
	w.Tree = root
	git := func(args ...string) string {
		s, e := w.git(ctx, args...)
		if e != nil {
			t.Fatal(args, e)
		}
		return s
	}
	git("switch", "-c", w.Branch)
	git("config", "user.name", "Fixture")
	git("config", "user.email", "test@example.invalid")
	w.BaseSHA = git("rev-parse", "HEAD")
	for _, name := range []string{"owned", "user"} {
		if e := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); e != nil {
			t.Fatal(e)
		}
	}
	idx, closeIndex, e := w.workflowIndex(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer closeIndex()
	if _, e = idx("add", "--", "owned"); e != nil {
		t.Fatal(e)
	}
	tree, e := idx("write-tree")
	if e != nil {
		t.Fatal(e)
	}
	if git("diff", "--cached", "--name-only") != "" {
		t.Fatal("modified index")
	}
	checks := 0
	check := func() error { checks++; return nil }
	msg := "issue 123"
	commit, e := w.applyWorkflowCommit(ctx, tree, msg, false, check)
	if e != nil || commit == "" || checks != 2 || git("ls-tree", "--name-only", "HEAD") != "owned" {
		t.Fatal(commit, e, checks)
	}
	if got, e := w.applyWorkflowCommit(ctx, tree, msg, true, check); e != nil || got != commit || checks != 2 {
		t.Fatal("lost receipt", got, e)
	}
	if _, e := w.applyWorkflowCommit(ctx, tree, "other", true, check); e == nil {
		t.Fatal("different authorization")
	}
	git("add", "user")
	if _, e := w.applyWorkflowCommit(ctx, tree, msg, true, check); e == nil || git("diff", "--cached", "--name-only") != "user" {
		t.Fatal("user index")
	}
}
