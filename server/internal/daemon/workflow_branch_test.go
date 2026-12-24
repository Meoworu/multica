package daemon

import (
	"path/filepath"
	"testing"
)

func workflowTestRepo(t *testing.T) (string, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(filepath.Dir(root), filepath.Base(root)+"-remote.git")
	for _, args := range [][]string{{"init", "-b", "master"}, {"-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "base"}, {"clone", "--bare", root, remote}, {"remote", "add", "origin", remote}} {
		if _, err := checkoutGit(t.Context(), root, nil, args...); err != nil {
			t.Fatal(args, err)
		}
	}
	return root, remote
}
