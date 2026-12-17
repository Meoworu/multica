package daemon

import (
	"os"
	"path/filepath"
	"testing"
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
