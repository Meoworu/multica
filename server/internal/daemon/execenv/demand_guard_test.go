package execenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercises a synthetic process boundary only. It does not certify any CLI.
func TestDemandGuardSynthetic(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("MULTICA_TEST_DEMAND_SANDBOX") != "1" {
		t.Skip("requires Darwin and opt-in Seatbelt fixture")
	}
	for _, guard := range []bool{false, true} {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		repo, tree, remote, objects := root+"/source", root+"/tree", root+"/remote.git", root+"/objects"
		run := func(dir, script string, member, fail bool) string {
			t.Helper()
			args := []string{"/bin/sh", "-ec", script}
			if guard && member {
				args = append([]string{"/usr/bin/sandbox-exec", "-p", `(version 1)(allow default)(deny network*)(deny file-write* (subpath "` + repo + `") (subpath "` + remote + `") (literal "` + tree + `/.git"))`}, args...)
			}
			c := exec.Command(args[0], args[1:]...)
			c.Dir = dir
			c.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0"}
			out, e := c.CombinedOutput()
			if (e != nil) != fail {
				t.Fatalf("%s: %v: %s", script, e, out)
			}
			return strings.TrimSpace(string(out))
		}
		run(root, `git init --bare remote.git; git init -b master source; cd source; git config user.name Fake; git config user.email test@example.org; echo base > button.txt; git add button.txt; git commit -m base; git remote add origin ../remote.git; git remote set-url origin "$HOME/remote.git"; git push origin master; git worktree add -b test ../tree; echo dirty >> button.txt; mkdir ../objects`, false, false)
		state := func() string {
			return run(tree, "git rev-parse HEAD; git branch --show-current; git ls-files -s; git ls-remote origin; git -C ../source diff", false, false)
		}
		before := state()
		run(tree, "echo edit > button.txt; git diff -- button.txt", true, false)
		tmp := "export GIT_OBJECT_DIRECTORY=" + objects + " GIT_ALTERNATE_OBJECT_DIRECTORIES=" + repo + "/.git/objects GIT_INDEX_FILE=" + root + "/scratch; "
		id := run(tree, tmp+"git read-tree HEAD; git add button.txt; git write-tree", true, false)
		if run(tree, tmp+"git show "+id+":button.txt", true, false) != "edit" {
			t.Fatal("candidate unreadable")
		}
		for _, cmd := range []string{"git commit -am test", "git switch -c second", "git fetch origin master", "git push origin HEAD:refs/heads/other"} {
			run(tree, "/bin/sh -ec '"+cmd+"'", true, guard)
		}
		if guard && state() != before {
			t.Fatal("protected state changed")
		}
	}
}
