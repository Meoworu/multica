package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGeneralSandbox(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	real := filepath.Join(root, "source")
	frozen := filepath.Join(root, "candidate")
	runtimeRoot := filepath.Join(root, "runtime")
	for _, p := range []string{real, frozen, runtimeRoot} {
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	out := filepath.Join(root, "result.json")
	fakeDirectMember(t, real, "code", "secret")
	fakeDirectMember(t, frozen, "code", "frozen")
	fakeDirectMember(t, real, ".git/HEAD", "ref: refs/heads/topic")
	if _, _, e := generalSandbox(Task{}, "/bin/sh", runtimeRoot); e == nil {
		t.Fatal("missing isolation accepted")
	}
	task := Task{generalReviewDir: frozen, generalSource: real, directEnv: map[string]string{"QSPEC_RESULT_FILE": out}}
	tool, argv, e := generalSandbox(task, "/bin/sh", runtimeRoot)
	if e != nil {
		t.Fatal(e)
	}
	argv = append(argv, "-c", `set -e
 test "$(cat "$1/code")" = "frozen"
 if cat "$2/code"; then exit 11; fi
 if (echo unsafe > "$1/code"); then exit 12; fi
 if (echo unsafe > "$2/code"); then exit 13; fi
 if (echo unsafe > "$2/.git/HEAD"); then exit 14; fi
 echo report > "$3"`, "fixture", frozen, real, out)
	cmd := exec.CommandContext(t.Context(), tool, argv...)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("%v: %s", e, b)
	}
	if b, e := os.ReadFile(filepath.Join(real, ".git", "HEAD")); e != nil || string(b) != "ref: refs/heads/topic" {
		t.Fatal("changed Git metadata")
	}
	if b, e := os.ReadFile(out); e != nil || string(b) != "report\n" {
		t.Fatal(string(b), e)
	}
}
